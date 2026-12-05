// Package mcpauth is the OAuth 2.1 authorization server in front of /mcp for
// remote MCP clients (ChatGPT, claude.ai): protected resource metadata
// (RFC 9728), server metadata (RFC 8414), dynamic client registration
// (RFC 7591), authorization code + PKCE S256, rotating refresh tokens with
// reuse detection, revocation (RFC 7009) and audience binding (RFC 8707).
//
// ponytail: shiplog-only for now. The protocol half (metadata, registration,
// redirect and PKCE rules, rotation) belongs in kit once MindForge's
// mcpconnect moves onto it; storage stays per app since grants reference
// each app's tenant table.
package mcpauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/authtoken"
	"github.com/nayanjaiswal1/kit/mcp"
)

const (
	// AccessPrefix marks OAuth access tokens; personal MCP tokens use "shp_".
	AccessPrefix  = "shpa_"
	refreshPrefix = "shpr_"

	AccessTTL  = time.Hour
	RefreshTTL = 30 * 24 * time.Hour
	codeTTL    = 5 * time.Minute

	// MaxGrants bounds connected apps per user (the list is unpaginated).
	MaxGrants = 50
	// maxRegistrationsPerHour caps open client registration across the server.
	// ponytail: one global cap; per-IP limits when real traffic needs them.
	maxRegistrationsPerHour = 500

	maxRedirectURIs = 10
	maxURILen       = 2048
	maxClientName   = 100
	maxTokenLen     = 128
)

var (
	// ErrUnknownClient means the client_id or redirect_uri cannot be trusted,
	// so the error is shown to the user instead of redirected.
	ErrUnknownClient   = errors.New("mcpauth: unknown client or redirect_uri")
	ErrNotMember       = errors.New("mcpauth: not a member of the workspace")
	ErrTooManyGrants   = errors.New("mcpauth: too many connected apps")
	errTooManyClients  = errors.New("mcpauth: registration limit reached")
	errInvalidRedirect = errors.New("mcpauth: invalid redirect_uri")
)

// Error is an OAuth error response (RFC 6749 §5.2).
type Error struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Description }

func invalidGrant(desc string) *Error { return &Error{"invalid_grant", desc} }

// Service issues and checks OAuth tokens for one MCP endpoint.
type Service struct {
	pool     *pgxpool.Pool
	issuer   string // the public origin; also the authorization server id
	resource string // the MCP endpoint, the tokens' only audience
}

// New serves publicURL as the issuer and publicURL+"/mcp" as the resource.
func New(pool *pgxpool.Pool, publicURL string) *Service {
	issuer := strings.TrimRight(publicURL, "/")
	return &Service{pool: pool, issuer: issuer, resource: issuer + "/mcp"}
}

// validRedirectURI allows absolute https URLs, and http only on loopback
// (native clients). No fragments or credentials.
func validRedirectURI(raw string) bool {
	if raw == "" || len(raw) > maxURILen {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" || u.User != nil || u.Opaque != "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := u.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

// validChallenge accepts an S256 challenge: base64url of a SHA-256 digest.
func validChallenge(c string) bool {
	b, err := base64.RawURLEncoding.DecodeString(c)
	return err == nil && len(b) == sha256.Size
}

// verifyPKCE checks an RFC 7636 verifier (43-128 unreserved characters)
// against its S256 challenge.
func verifyPKCE(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	for _, r := range verifier {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~", r)) {
			return false
		}
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

// resourceOK reports whether a client's RFC 8707 resource names this MCP
// endpoint. Omitted is accepted: the endpoint is the only resource.
func (s *Service) resourceOK(resource string) bool {
	return resource == "" || strings.TrimRight(resource, "/") == s.resource
}

// cleanName strips control characters and bounds a client-supplied name.
func cleanName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > maxClientName {
		name = strings.TrimSpace(string(r[:maxClientName]))
	}
	if name == "" {
		return "MCP client"
	}
	return name
}

// Client is a registered OAuth client.
type Client struct {
	ID           string   `json:"client_id"`
	Name         string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
	IssuedAt     int64    `json:"client_id_issued_at"`
}

// Register stores a public client (RFC 7591). Registrations never granted
// are pruned after a day.
func (s *Service) Register(ctx context.Context, name string, redirectURIs []string) (Client, error) {
	if len(redirectURIs) == 0 || len(redirectURIs) > maxRedirectURIs {
		return Client{}, errInvalidRedirect
	}
	for _, u := range redirectURIs {
		if !validRedirectURI(u) {
			return Client{}, errInvalidRedirect
		}
	}
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM oauth_clients c WHERE c.created_at < now() - interval '1 day' AND c.granted_at IS NULL
		 AND NOT EXISTS (SELECT 1 FROM oauth_codes o WHERE o.client_id = c.id)`); err != nil {
		return Client{}, fmt.Errorf("mcpauth: prune clients: %w", err)
	}
	c := Client{ID: authtoken.RandomHex(16), Name: cleanName(name), RedirectURIs: redirectURIs}
	var created time.Time
	err := s.pool.QueryRow(ctx,
		`INSERT INTO oauth_clients (id, name, redirect_uris)
		 SELECT $1, $2, $3
		 WHERE (SELECT count(*) FROM oauth_clients WHERE created_at > now() - interval '1 hour') < $4
		 RETURNING created_at`, c.ID, c.Name, c.RedirectURIs, maxRegistrationsPerHour).Scan(&created)
	if errors.Is(err, pgx.ErrNoRows) {
		return Client{}, errTooManyClients
	}
	if err != nil {
		return Client{}, fmt.Errorf("mcpauth: register client: %w", err)
	}
	c.IssuedAt = created.Unix()
	return c, nil
}

// AuthRequest is the query of an authorization request.
type AuthRequest struct {
	ClientID            string `json:"client_id"`
	RedirectURI         string `json:"redirect_uri"`
	ResponseType        string `json:"response_type"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	State               string `json:"state"`
	Resource            string `json:"resource"`
}

// Check validates an authorization request. ErrUnknownClient must be shown
// to the user; an *Error goes back to the (now trusted) redirect_uri.
func (s *Service) Check(ctx context.Context, req AuthRequest) (Client, error) {
	var c Client
	err := s.pool.QueryRow(ctx, `SELECT id, name, redirect_uris FROM oauth_clients WHERE id = $1`, req.ClientID).
		Scan(&c.ID, &c.Name, &c.RedirectURIs)
	if errors.Is(err, pgx.ErrNoRows) {
		return Client{}, ErrUnknownClient
	}
	if err != nil {
		return Client{}, fmt.Errorf("mcpauth: load client: %w", err)
	}
	registered := false
	for _, u := range c.RedirectURIs {
		registered = registered || u == req.RedirectURI // exact match, no prefix or port wildcards
	}
	if !registered {
		return Client{}, ErrUnknownClient
	}
	switch {
	case req.ResponseType != "code":
		return c, &Error{"unsupported_response_type", "Only response_type=code is supported."}
	case req.CodeChallengeMethod != "S256" || !validChallenge(req.CodeChallenge):
		return c, &Error{"invalid_request", "PKCE with code_challenge_method=S256 is required."}
	case !s.resourceOK(req.Resource):
		return c, &Error{"invalid_target", "Unknown resource; use " + s.resource + "."}
	}
	return c, nil
}

// ErrorRedirect sends an authorization error back to the client.
func (s *Service) ErrorRedirect(req AuthRequest, e *Error) string {
	return s.redirect(req, map[string]string{"error": e.Code, "error_description": e.Description})
}

func (s *Service) redirect(req AuthRequest, params map[string]string) string {
	u, _ := url.Parse(req.RedirectURI) // validated at registration
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	if req.State != "" {
		q.Set("state", req.State)
	}
	q.Set("iss", s.issuer) // RFC 9207
	u.RawQuery = q.Encode()
	return u.String()
}

// Approve records the user's consent for one workspace and returns the
// redirect carrying a single-use code.
func (s *Service) Approve(ctx context.Context, userID, workspaceID string, req AuthRequest) (string, error) {
	if _, err := s.Check(ctx, req); err != nil {
		return "", err
	}
	var others int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM oauth_grants WHERE user_id = $1 AND NOT (client_id = $2 AND workspace_id = $3)`,
		userID, req.ClientID, workspaceID).Scan(&others); err != nil {
		return "", fmt.Errorf("mcpauth: count grants: %w", err)
	}
	if others >= MaxGrants {
		return "", ErrTooManyGrants
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM oauth_codes WHERE expires_at < now()`); err != nil {
		return "", fmt.Errorf("mcpauth: prune codes: %w", err)
	}
	code := authtoken.RandomHex(32)
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO oauth_codes (code_hash, client_id, user_id, workspace_id, redirect_uri, code_challenge, resource, expires_at)
		 SELECT $1, $2, m.user_id, m.workspace_id, $5, $6, $7, now() + $8::int * interval '1 second'
		 FROM workspace_members m WHERE m.user_id = $3 AND m.workspace_id = $4`,
		authtoken.Hash(code), req.ClientID, userID, workspaceID, req.RedirectURI, req.CodeChallenge, s.resource, int(codeTTL.Seconds()))
	if err != nil {
		return "", fmt.Errorf("mcpauth: store code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", ErrNotMember
	}
	return s.redirect(req, map[string]string{"code": code}), nil
}

// Tokens is a token endpoint response.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

func newTokens() (Tokens, string, string) {
	access, refresh := AccessPrefix+authtoken.RandomHex(32), refreshPrefix+authtoken.RandomHex(32)
	return Tokens{AccessToken: access, TokenType: "Bearer", ExpiresIn: int(AccessTTL.Seconds()), RefreshToken: refresh},
		authtoken.Hash(access), authtoken.Hash(refresh)
}

// ExchangeCode redeems an authorization code. The code is spent even when a
// check fails, so a stolen code cannot be retried against the verifier.
func (s *Service) ExchangeCode(ctx context.Context, code, clientID, redirectURI, verifier, resource string) (Tokens, error) {
	if code == "" || len(code) > maxTokenLen {
		return Tokens{}, invalidGrant("The authorization code is invalid or expired.")
	}
	if !s.resourceOK(resource) {
		return Tokens{}, &Error{"invalid_target", "Unknown resource; use " + s.resource + "."}
	}
	var (
		gotClient, userID, workspaceID, gotRedirect, challenge, gotResource string
		fresh                                                               bool
	)
	err := s.pool.QueryRow(ctx,
		`DELETE FROM oauth_codes WHERE code_hash = $1
		 RETURNING client_id, user_id::text, workspace_id::text, redirect_uri, code_challenge, resource, expires_at > now()`,
		authtoken.Hash(code)).Scan(&gotClient, &userID, &workspaceID, &gotRedirect, &challenge, &gotResource, &fresh)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tokens{}, invalidGrant("The authorization code is invalid or expired.")
	}
	if err != nil {
		return Tokens{}, fmt.Errorf("mcpauth: redeem code: %w", err)
	}
	switch {
	case !fresh:
		return Tokens{}, invalidGrant("The authorization code is invalid or expired.")
	case clientID != gotClient:
		return Tokens{}, invalidGrant("client_id does not match the authorization request.")
	case redirectURI != gotRedirect:
		return Tokens{}, invalidGrant("redirect_uri does not match the authorization request.")
	case !verifyPKCE(verifier, challenge):
		return Tokens{}, invalidGrant("code_verifier does not match code_challenge.")
	case gotResource != s.resource:
		return Tokens{}, &Error{"invalid_target", "The code was issued for another resource."}
	}
	t, accessHash, refreshHash := newTokens()
	// One grant per client, user and workspace: consenting again replaces its
	// tokens. The cap check and upsert are one statement.
	var grantID string
	err = s.pool.QueryRow(ctx,
		`WITH g AS (
		   INSERT INTO oauth_grants (client_id, user_id, workspace_id, resource, access_hash, access_expires_at, refresh_hash, refresh_expires_at)
		   SELECT $1, $2, $3, $4, $5, now() + $6::int * interval '1 second', $7, now() + $8::int * interval '1 second'
		   WHERE (SELECT count(*) FROM oauth_grants WHERE user_id = $2 AND NOT (client_id = $1 AND workspace_id = $3)) < $9
		   ON CONFLICT (client_id, user_id, workspace_id) DO UPDATE SET
		     resource = EXCLUDED.resource, access_hash = EXCLUDED.access_hash, access_expires_at = EXCLUDED.access_expires_at,
		     refresh_hash = EXCLUDED.refresh_hash, refresh_expires_at = EXCLUDED.refresh_expires_at
		   RETURNING id
		 ), c AS (
		   UPDATE oauth_clients SET granted_at = now() WHERE id = $1 AND granted_at IS NULL AND EXISTS (SELECT 1 FROM g)
		 )
		 SELECT id::text FROM g`,
		gotClient, userID, workspaceID, s.resource, accessHash, int(AccessTTL.Seconds()), refreshHash, int(RefreshTTL.Seconds()), MaxGrants,
	).Scan(&grantID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" { // left the workspace since consenting
		return Tokens{}, invalidGrant("The user is no longer a member of the granted workspace.")
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Tokens{}, invalidGrant("Too many connected apps; disconnect one in shiplog first.")
	}
	if err != nil {
		return Tokens{}, fmt.Errorf("mcpauth: create grant: %w", err)
	}
	return t, nil
}

// Refresh rotates a refresh token. Presenting a token that was already
// rotated away revokes the whole grant (OAuth 2.1 §4.3.1).
func (s *Service) Refresh(ctx context.Context, raw, clientID, resource string) (Tokens, error) {
	if !strings.HasPrefix(raw, refreshPrefix) || len(raw) > maxTokenLen {
		return Tokens{}, invalidGrant("The refresh token is invalid, expired or revoked.")
	}
	if !s.resourceOK(resource) {
		return Tokens{}, &Error{"invalid_target", "Unknown resource; use " + s.resource + "."}
	}
	old := authtoken.Hash(raw)
	t, accessHash, refreshHash := newTokens()
	var out error
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var grantID string
		err := tx.QueryRow(ctx,
			`UPDATE oauth_grants SET access_hash = $2, access_expires_at = now() + $3::int * interval '1 second',
			   refresh_hash = $4, refresh_expires_at = now() + $5::int * interval '1 second'
			 WHERE refresh_hash = $1 AND refresh_expires_at > now() AND ($6 = '' OR client_id = $6) AND resource = $7
			 RETURNING id::text`,
			old, accessHash, int(AccessTTL.Seconds()), refreshHash, int(RefreshTTL.Seconds()), clientID, s.resource).Scan(&grantID)
		if errors.Is(err, pgx.ErrNoRows) {
			out = invalidGrant("The refresh token is invalid, expired or revoked.")
			tag, err := tx.Exec(ctx,
				`DELETE FROM oauth_grants WHERE id = (SELECT grant_id FROM oauth_used_refresh WHERE token_hash = $1)`, old)
			if err != nil {
				return fmt.Errorf("revoke on reuse: %w", err)
			}
			if tag.RowsAffected() > 0 {
				slog.WarnContext(ctx, "mcpauth: rotated refresh token reused; grant revoked")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("rotate: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO oauth_used_refresh (token_hash, grant_id) VALUES ($1, $2)`, old, grantID); err != nil {
			return fmt.Errorf("record used token: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM oauth_used_refresh WHERE grant_id = $1 AND used_at < now() - $2::int * interval '1 second'`,
			grantID, int(RefreshTTL.Seconds())); err != nil {
			return fmt.Errorf("prune used tokens: %w", err)
		}
		return nil
	})
	if err != nil {
		return Tokens{}, fmt.Errorf("mcpauth: refresh: %w", err)
	}
	if out != nil {
		return Tokens{}, out
	}
	return t, nil
}

// Revoke ends the grant behind an access or refresh token (RFC 7009).
// Unknown tokens are not an error.
func (s *Service) Revoke(ctx context.Context, raw, clientID string) error {
	if raw == "" || len(raw) > maxTokenLen {
		return nil
	}
	h := authtoken.Hash(raw)
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM oauth_grants WHERE (access_hash = $1 OR refresh_hash = $1) AND ($2 = '' OR client_id = $2)`,
		h, clientID); err != nil {
		return fmt.Errorf("mcpauth: revoke: %w", err)
	}
	return nil
}

// Authenticate maps an OAuth access token to "<user id>/<workspace id>",
// the subject users.AuthenticateMCP returns for personal tokens. Tokens
// issued for another resource are rejected (audience check).
func (s *Service) Authenticate(ctx context.Context, raw string) (string, error) {
	if !strings.HasPrefix(raw, AccessPrefix) || len(raw) > maxTokenLen {
		return "", mcp.ErrInvalidToken
	}
	var subject string
	err := s.pool.QueryRow(ctx,
		`UPDATE oauth_grants SET last_used_at = now()
		 WHERE access_hash = $1 AND access_expires_at > now() AND resource = $2
		 RETURNING user_id::text || '/' || workspace_id::text`, authtoken.Hash(raw), s.resource).Scan(&subject)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", mcp.ErrInvalidToken
	}
	if err != nil {
		return "", fmt.Errorf("mcpauth: authenticate: %w", err)
	}
	return subject, nil
}

// Grant is a connected app as its user sees it.
type Grant struct {
	ID            string     `json:"id"`
	ClientName    string     `json:"client_name"`
	RedirectHost  string     `json:"redirect_host"`
	WorkspaceID   string     `json:"workspace_id"`
	WorkspaceName string     `json:"workspace_name"`
	CreatedAt     time.Time  `json:"created_at"`
	LastUsedAt    *time.Time `json:"last_used_at"`
}

// Grants lists the user's connected apps across workspaces, newest first.
func (s *Service) Grants(ctx context.Context, userID string) ([]Grant, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT g.id::text, c.name, c.redirect_uris[1], w.id::text, w.name, g.created_at, g.last_used_at
		 FROM oauth_grants g JOIN oauth_clients c ON c.id = g.client_id JOIN workspaces w ON w.id = g.workspace_id
		 WHERE g.user_id = $1 ORDER BY g.created_at DESC LIMIT $2`, userID, MaxGrants)
	if err != nil {
		return nil, fmt.Errorf("mcpauth: list grants: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Grant, error) {
		var g Grant
		var redirect string
		err := r.Scan(&g.ID, &g.ClientName, &redirect, &g.WorkspaceID, &g.WorkspaceName, &g.CreatedAt, &g.LastUsedAt)
		g.RedirectHost = redirectHost(redirect)
		return g, err
	})
	if err != nil {
		return nil, fmt.Errorf("mcpauth: scan grants: %w", err)
	}
	return out, nil
}

// DeleteGrant disconnects one of the user's apps; false when not found.
func (s *Service) DeleteGrant(ctx context.Context, userID, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM oauth_grants WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return false, fmt.Errorf("mcpauth: delete grant: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func redirectHost(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}
