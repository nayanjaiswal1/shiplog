package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/shiplog/backend/pkg/httputil"
)

// Cookie names. access_token and refresh_token are httpOnly; csrf_token is
// readable so the client can echo it in X-CSRF-Token.
const (
	AccessCookie  = "access_token"
	RefreshCookie = "refresh_token"
	CSRFCookie    = "csrf_token"
	CSRFHeader    = "X-CSRF-Token"
)

// Config carries everything application-specific: secrets, lifetimes and the
// refresh-token table. The table needs the columns
// (user_id, token_hash UNIQUE, family_id, expires_at, rotated_at, revoked_at).
type Config struct {
	JWTSecret         string
	JWTSecretPrevious string
	CookieSecret      string
	AccessTTL         time.Duration
	RefreshTTL        time.Duration
	// ReuseGrace is how long after a rotation a replay of the old refresh
	// token counts as a multi-tab race rather than theft.
	ReuseGrace    time.Duration
	SecureCookies bool
	RefreshTable  string
}

// Sessions mints, rotates, checks and revokes sessions.
type Sessions struct {
	cfg   Config
	pool  *pgxpool.Pool
	table string // sanitized identifier
}

// New validates cfg. Secrets must be at least 32 bytes and distinct.
func New(cfg Config, pool *pgxpool.Pool) (*Sessions, error) {
	if len(cfg.JWTSecret) < 32 || len(cfg.CookieSecret) < 32 {
		return nil, errors.New("auth: JWT and cookie secrets must be at least 32 bytes")
	}
	if cfg.JWTSecret == cfg.CookieSecret {
		return nil, errors.New("auth: JWT and cookie secrets must differ")
	}
	if cfg.AccessTTL <= 0 || cfg.RefreshTTL <= cfg.AccessTTL || cfg.RefreshTable == "" {
		return nil, errors.New("auth: invalid TTLs or missing refresh table")
	}
	return &Sessions{cfg: cfg, pool: pool, table: pgx.Identifier{cfg.RefreshTable}.Sanitize()}, nil
}

type ctxKey struct{}

// UserID returns the authenticated user set by RequireAuth.
func UserID(ctx context.Context) (string, bool) {
	c, ok := ctx.Value(ctxKey{}).(*Claims)
	if !ok {
		return "", false
	}
	return c.UserID, true
}

// Start begins a new session family for userID and sets the three cookies.
func (s *Sessions) Start(ctx context.Context, w http.ResponseWriter, userID string) error {
	raw, err := RandomHex(32)
	if err != nil {
		return err
	}
	var familyID string
	if err := s.pool.QueryRow(ctx,
		`INSERT INTO `+s.table+` (user_id, token_hash, family_id, expires_at)
		 VALUES ($1, $2, gen_random_uuid(), $3) RETURNING family_id::text`,
		userID, HashToken(raw), time.Now().Add(s.cfg.RefreshTTL),
	).Scan(&familyID); err != nil {
		return fmt.Errorf("auth: insert session: %w", err)
	}
	return s.setCookies(w, userID, familyID, raw)
}

func (s *Sessions) setCookies(w http.ResponseWriter, userID, familyID, rawRefresh string) error {
	access, err := s.createAccessToken(userID, familyID)
	if err != nil {
		return err
	}
	csrf, err := s.CreateCSRFToken()
	if err != nil {
		return err
	}
	s.setCookie(w, AccessCookie, access, s.cfg.AccessTTL, true)
	s.setCookie(w, RefreshCookie, rawRefresh, s.cfg.RefreshTTL, true)
	// The CSRF cookie lives as long as the refresh token: the silent refresh
	// itself requires it, and it runs exactly when the access token has died.
	s.setCookie(w, CSRFCookie, csrf, s.cfg.RefreshTTL, false)
	return nil
}

func (s *Sessions) setCookie(w http.ResponseWriter, name, value string, ttl time.Duration, httpOnly bool) {
	maxAge := int(ttl.Seconds())
	if ttl < 0 {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: httpOnly, SameSite: http.SameSiteLaxMode, Secure: s.cfg.SecureCookies,
	})
}

func (s *Sessions) clearCookies(w http.ResponseWriter) {
	for _, n := range []string{AccessCookie, RefreshCookie, CSRFCookie} {
		s.setCookie(w, n, "", -1, n != CSRFCookie)
	}
}

// replayAction is what HandleRefresh does with an already-consumed token.
type replayAction int

const (
	replayRevokeFamily     replayAction = iota // outside grace: treat as theft
	replayReissueSuccessor                     // inside grace, successor live: answer like the winner did
	replayReject                               // inside grace, successor gone: refuse, revoke nothing
)

func classifyReplay(rotatedAt *time.Time, now time.Time, grace time.Duration, successorLive bool) replayAction {
	if rotatedAt == nil || now.Sub(*rotatedAt) > grace {
		return replayRevokeFamily
	}
	if successorLive {
		return replayReissueSuccessor
	}
	return replayReject
}

// HandleRefresh rotates the refresh token. The claim and the successor insert
// are one statement, so two concurrent refreshes cannot both rotate; replaying
// a rotated token outside the grace window revokes the whole family.
func (s *Sessions) HandleRefresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(RefreshCookie)
	if err != nil || cookie.Value == "" {
		httputil.WriteError(w, http.StatusUnauthorized, "No refresh token.")
		return
	}
	tokenHash := HashToken(cookie.Value)
	rawNext, nextHash := s.successorRefreshToken(cookie.Value)

	var userID, familyID string
	err = s.pool.QueryRow(r.Context(),
		`WITH rotated AS (
			UPDATE `+s.table+` SET rotated_at = now(), revoked_at = now()
			WHERE token_hash = $1 AND rotated_at IS NULL AND revoked_at IS NULL AND expires_at > now()
			RETURNING user_id, family_id
		), inserted AS (
			INSERT INTO `+s.table+` (user_id, token_hash, family_id, expires_at)
			SELECT user_id, $2, family_id, $3 FROM rotated
		)
		SELECT user_id::text, family_id::text FROM rotated`,
		tokenHash, nextHash, time.Now().Add(s.cfg.RefreshTTL),
	).Scan(&userID, &familyID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Error("auth: refresh rotate", "error", err)
			httputil.WriteError(w, http.StatusInternalServerError, "Refresh failed.")
			return
		}
		var rotatedAt *time.Time
		var successorLive bool
		lookupErr := s.pool.QueryRow(r.Context(),
			`SELECT p.family_id::text, p.user_id::text, p.rotated_at,
			        EXISTS (SELECT 1 FROM `+s.table+` n WHERE n.token_hash = $2 AND n.revoked_at IS NULL AND n.expires_at > now())
			 FROM `+s.table+` p
			 WHERE p.token_hash = $1 AND (p.rotated_at IS NOT NULL OR p.revoked_at IS NOT NULL)`,
			tokenHash, nextHash,
		).Scan(&familyID, &userID, &rotatedAt, &successorLive)
		if errors.Is(lookupErr, pgx.ErrNoRows) {
			httputil.WriteError(w, http.StatusUnauthorized, "Invalid or expired refresh token.")
			return
		}
		if lookupErr != nil {
			slog.Error("auth: refresh replay lookup", "error", lookupErr)
			httputil.WriteError(w, http.StatusInternalServerError, "Refresh failed.")
			return
		}
		switch classifyReplay(rotatedAt, time.Now(), s.cfg.ReuseGrace, successorLive) {
		case replayReject:
			httputil.WriteError(w, http.StatusUnauthorized, "Invalid or expired refresh token.")
			return
		case replayRevokeFamily:
			if _, err := s.pool.Exec(r.Context(),
				`UPDATE `+s.table+` SET revoked_at = now() WHERE family_id = $1 AND revoked_at IS NULL`, familyID,
			); err != nil {
				slog.Error("auth: refresh revoke family", "error", err)
			}
			s.clearCookies(w)
			httputil.WriteError(w, http.StatusUnauthorized, "Session reuse detected. Session revoked.")
			return
		case replayReissueSuccessor:
			// fall through: re-send the same successor the winning request issued
		}
	}

	if err := s.setCookies(w, userID, familyID, rawNext); err != nil {
		slog.Error("auth: refresh set cookies", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Refresh failed.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]bool{"refreshed": true})
}

// HandleLogout revokes the caller's refresh family. Because RequireAuth checks
// the family on every request, the access token dies with it.
func (s *Sessions) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(RefreshCookie); err == nil && cookie.Value != "" {
		if _, err := s.pool.Exec(r.Context(),
			`UPDATE `+s.table+` SET revoked_at = now()
			 WHERE family_id = (SELECT family_id FROM `+s.table+` WHERE token_hash = $1) AND revoked_at IS NULL`,
			HashToken(cookie.Value),
		); err != nil {
			// Keep the cookies so the client can retry; clearing them would orphan a live session.
			slog.Error("auth: logout", "error", err)
			httputil.WriteError(w, http.StatusServiceUnavailable, "Could not sign out. Please try again.")
			return
		}
	}
	s.clearCookies(w)
	httputil.WriteJSON(w, http.StatusOK, map[string]bool{"signed_out": true})
}

// RequireAuth accepts a request only with a valid access token whose refresh
// family is still live, so logout and reuse detection take effect at once.
func (s *Sessions) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(AccessCookie)
		if err != nil {
			httputil.WriteError(w, http.StatusUnauthorized, "Authentication required.")
			return
		}
		claims, err := s.parseAccessToken(cookie.Value)
		if err != nil {
			httputil.WriteError(w, http.StatusUnauthorized, "Authentication required.")
			return
		}
		var live bool
		if err := s.pool.QueryRow(r.Context(),
			`SELECT EXISTS (SELECT 1 FROM `+s.table+`
			 WHERE family_id = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > now())`,
			claims.FamilyID, claims.UserID,
		).Scan(&live); err != nil {
			slog.Error("auth: session check", "error", err)
			httputil.WriteError(w, http.StatusServiceUnavailable, "Could not verify session.")
			return
		}
		if !live {
			httputil.WriteError(w, http.StatusUnauthorized, "Authentication required.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, claims)))
	})
}

// RequireCSRF enforces the signed double-submit pattern on unsafe methods: the
// header must equal the cookie and both must carry a valid signature.
func (s *Sessions) RequireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		cookie, err := r.Cookie(CSRFCookie)
		header := r.Header.Get(CSRFHeader)
		if err != nil || cookie.Value == "" || !s.ValidCSRFToken(cookie.Value) || !s.ValidCSRFToken(header) ||
			subtle.ConstantTimeCompare([]byte(header), []byte(cookie.Value)) != 1 {
			httputil.WriteError(w, http.StatusForbidden, "CSRF token invalid.")
			return
		}
		next.ServeHTTP(w, r)
	})
}
