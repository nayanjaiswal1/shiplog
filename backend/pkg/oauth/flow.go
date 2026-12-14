// Package oauth runs a provider sign-in (authorization-code flow) and hands the
// browser a session. Copied from MindForge's social login and made
// provider/table-agnostic.
//
// Flow: GET redirect sets a state cookie (CSRF on the callback) and a nonce
// cookie, then sends the browser to the provider. The callback checks state,
// exchanges the code, resolves the local user and stores a one-time exchange
// token bound to the nonce's hash, then redirects to the frontend's
// /auth/callback. That route posts {token, nonce} to HandleExchange, which
// claims the token atomically and starts the session. Binding to the nonce
// stops an attacker from planting their own finished login in a victim's
// browser (login CSRF).
package oauth

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"github.com/nayanjaiswal1/shiplog/backend/pkg/auth"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/httputil"
)

// NonceCookie is read and cleared by the frontend's /auth/callback route.
const NonceCookie = "oauth_nonce"

const (
	flowCookieTTL    = 5 * time.Minute
	exchangeTokenTTL = 2 * time.Minute
)

// ResolveUser finds or creates the local user for a provider token and
// returns its id. It is the application's hook (store the upstream token,
// link the identity).
type ResolveUser func(ctx context.Context, token *oauth2.Token) (userID string, err error)

// Config is the application-specific part of a flow. ExchangeTable needs the
// columns (token_hash UNIQUE, user_id, nonce_hash, expires_at, consumed_at).
type Config struct {
	Provider      string
	OAuth2        *oauth2.Config
	FrontendURL   string
	SecureCookies bool
	ExchangeTable string
}

// Flow serves the three endpoints of one provider.
type Flow struct {
	cfg      Config
	table    string
	pool     *pgxpool.Pool
	sessions *auth.Sessions
	resolve  ResolveUser
}

// New builds a flow.
func New(cfg Config, pool *pgxpool.Pool, sessions *auth.Sessions, resolve ResolveUser) *Flow {
	return &Flow{cfg: cfg, table: pgx.Identifier{cfg.ExchangeTable}.Sanitize(), pool: pool, sessions: sessions, resolve: resolve}
}

func (f *Flow) stateCookie() string { return "oauth_state_" + f.cfg.Provider }

func (f *Flow) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: f.cfg.SecureCookies,
	})
}

// HandleRedirect starts the flow.
func (f *Flow) HandleRedirect(w http.ResponseWriter, r *http.Request) {
	state, err := auth.RandomHex(16)
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "Failed to start sign-in.")
		return
	}
	nonce, err := auth.RandomHex(16)
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "Failed to start sign-in.")
		return
	}
	f.setCookie(w, f.stateCookie(), state, int(flowCookieTTL.Seconds()))
	f.setCookie(w, NonceCookie, nonce, int(flowCookieTTL.Seconds()))
	http.Redirect(w, r, f.cfg.OAuth2.AuthCodeURL(state, oauth2.AccessTypeOnline), http.StatusTemporaryRedirect)
}

// HandleCallback receives the provider redirect.
func (f *Flow) HandleCallback(w http.ResponseWriter, r *http.Request) {
	// The success redirect carries the exchange token in its query string.
	w.Header().Set("Referrer-Policy", "no-referrer")
	fail := func(code string) {
		http.Redirect(w, r, f.cfg.FrontendURL+"/login?error="+url.QueryEscape(code), http.StatusTemporaryRedirect)
	}

	stateCookie, err := r.Cookie(f.stateCookie())
	if err != nil || stateCookie.Value == "" ||
		subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(r.URL.Query().Get("state"))) != 1 {
		fail("state_mismatch")
		return
	}
	f.setCookie(w, f.stateCookie(), "", -1)
	// The nonce cookie must survive: the frontend callback forwards and clears it.
	nonceCookie, err := r.Cookie(NonceCookie)
	if err != nil || nonceCookie.Value == "" {
		fail("state_mismatch")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		fail("missing_code")
		return
	}

	token, err := f.cfg.OAuth2.Exchange(r.Context(), code)
	if err != nil {
		slog.Error("oauth: exchange code", "provider", f.cfg.Provider, "error", err)
		fail("exchange_failed")
		return
	}
	userID, err := f.resolve(r.Context(), token)
	if err != nil {
		slog.Error("oauth: resolve user", "provider", f.cfg.Provider, "error", err)
		fail("account_error")
		return
	}

	exchange, err := auth.RandomHex(32)
	if err != nil {
		fail("server_error")
		return
	}
	if _, err := f.pool.Exec(r.Context(),
		`INSERT INTO `+f.table+` (token_hash, user_id, nonce_hash, expires_at) VALUES ($1, $2, $3, $4)`,
		auth.HashToken(exchange), userID, auth.HashToken(nonceCookie.Value), time.Now().Add(exchangeTokenTTL),
	); err != nil {
		slog.Error("oauth: store exchange token", "error", err)
		fail("server_error")
		return
	}
	http.Redirect(w, r, f.cfg.FrontendURL+"/auth/callback?token="+exchange, http.StatusTemporaryRedirect)
}

// HandleExchange consumes a one-time exchange token and starts the session.
// Called server-to-server by the frontend's /auth/callback route.
func (f *Flow) HandleExchange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
		Nonce string `json:"nonce"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	if req.Token == "" || req.Nonce == "" || len(req.Token) > 128 || len(req.Nonce) > 128 {
		httputil.WriteError(w, http.StatusBadRequest, "Token and nonce are required.")
		return
	}
	// Claim in the same statement that checks, so two concurrent posts of one
	// token cannot both mint a session.
	var userID, nonceHash string
	err := f.pool.QueryRow(r.Context(),
		`UPDATE `+f.table+` SET consumed_at = now()
		 WHERE token_hash = $1 AND consumed_at IS NULL AND expires_at > now()
		 RETURNING user_id::text, nonce_hash`,
		auth.HashToken(req.Token),
	).Scan(&userID, &nonceHash)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Error("oauth: claim exchange token", "error", err)
		}
		httputil.WriteError(w, http.StatusUnauthorized, "Invalid or expired sign-in.")
		return
	}
	if subtle.ConstantTimeCompare([]byte(nonceHash), []byte(auth.HashToken(req.Nonce))) != 1 {
		httputil.WriteError(w, http.StatusUnauthorized, "Invalid or expired sign-in.")
		return
	}
	if err := f.sessions.Start(r.Context(), w, userID); err != nil {
		slog.Error("oauth: start session", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Sign-in failed.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]bool{"signed_in": true})
}
