package mcpauth

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/mcp"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
)

// RFC 7636 Appendix B.
const (
	verifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
)

func TestVerifyPKCE(t *testing.T) {
	for _, tc := range []struct {
		name, verifier, challenge string
		ok                        bool
	}{
		{"rfc vector", verifier, challenge, true},
		{"wrong verifier", verifier[:42] + "Y", challenge, false},
		{"too short", verifier[:42], challenge, false},
		{"too long", strings.Repeat("a", 129), challenge, false},
		{"bad character", verifier[:42] + "+", challenge, false},
		{"empty challenge", verifier, "", false},
		{"plain method", verifier, verifier, false},
	} {
		if got := verifyPKCE(tc.verifier, tc.challenge); got != tc.ok {
			t.Errorf("%s: verifyPKCE = %v, want %v", tc.name, got, tc.ok)
		}
	}
	if !validChallenge(challenge) || validChallenge(verifier+"x") || validChallenge("") {
		t.Error("validChallenge must accept only a base64url SHA-256 digest")
	}
}

func TestValidRedirectURI(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://chatgpt.com/connector_platform_oauth_redirect": true,
		"https://claude.ai/api/mcp/auth_callback?x=1":           true,
		"http://localhost:6274/oauth/callback":                  true,
		"http://127.0.0.1:33418/cb":                             true,
		"http://[::1]:8080/cb":                                  true,
		"http://example.com/cb":                                 false,
		"http://localhost.evil.com/cb":                          false,
		"https://example.com/cb#frag":                           false,
		"https://user:pw@example.com/cb":                        false,
		"cursor://anysphere.cursor-mcp/oauth/callback":          false,
		"javascript:alert(1)":                                   false,
		"/relative":                                             false,
		"":                                                      false,
	} {
		if got := validRedirectURI(raw); got != ok {
			t.Errorf("validRedirectURI(%q) = %v, want %v", raw, got, ok)
		}
	}
}

const redirect = "https://chatgpt.com/cb"

// setup returns a service, a user who belongs to one workspace, that
// workspace, and an approved code for a fresh client.
func setup(t *testing.T) (s *Service, userID, workspaceID, clientID, code string) {
	ctx := context.Background()
	pool := dbtest.New(t, migrations.FS)
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (github_id, login, github_token_enc) VALUES (1, 'alice', '\x00') RETURNING id::text`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO workspaces (name) VALUES ('acme') RETURNING id::text`).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, pool, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, workspaceID, userID)
	s = New(pool, "https://shiplog.example/")
	c, err := s.Register(ctx, "ChatGPT", []string{redirect})
	if err != nil {
		t.Fatal(err)
	}
	return s, userID, workspaceID, c.ID, approve(t, s, userID, workspaceID, c.ID)
}

func approve(t *testing.T, s *Service, userID, workspaceID, clientID string) string {
	t.Helper()
	to, err := s.Approve(context.Background(), userID, workspaceID, AuthRequest{
		ClientID: clientID, RedirectURI: redirect, ResponseType: "code",
		CodeChallenge: challenge, CodeChallengeMethod: "S256", State: "st", Resource: "https://shiplog.example/mcp",
	})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	if u.Query().Get("state") != "st" || u.Query().Get("iss") != "https://shiplog.example" {
		t.Fatalf("redirect %s lacks state or iss", to)
	}
	return u.Query().Get("code")
}

func oauthCode(err error) string {
	var oe *Error
	if errors.As(err, &oe) {
		return oe.Code
	}
	return ""
}

func TestAuthorizeChecks(t *testing.T) {
	s, userID, _, clientID, _ := setup(t)
	ctx := context.Background()
	good := AuthRequest{ClientID: clientID, RedirectURI: redirect, ResponseType: "code", CodeChallenge: challenge, CodeChallengeMethod: "S256"}
	if _, err := s.Check(ctx, good); err != nil {
		t.Fatalf("valid request: %v", err)
	}
	for name, mutate := range map[string]func(*AuthRequest){
		"unregistered redirect": func(r *AuthRequest) { r.RedirectURI = redirect + "/other" },
		"redirect prefix":       func(r *AuthRequest) { r.RedirectURI = "https://chatgpt.com/c" },
		"unknown client":        func(r *AuthRequest) { r.ClientID = "nope" },
	} {
		r := good
		mutate(&r)
		if _, err := s.Check(ctx, r); !errors.Is(err, ErrUnknownClient) {
			t.Errorf("%s: err = %v, want ErrUnknownClient (shown, never redirected)", name, err)
		}
	}
	for name, tc := range map[string]struct {
		mutate func(*AuthRequest)
		code   string
	}{
		"plain pkce":     {func(r *AuthRequest) { r.CodeChallengeMethod = "plain" }, "invalid_request"},
		"no challenge":   {func(r *AuthRequest) { r.CodeChallenge = "" }, "invalid_request"},
		"token flow":     {func(r *AuthRequest) { r.ResponseType = "token" }, "unsupported_response_type"},
		"other resource": {func(r *AuthRequest) { r.Resource = "https://evil.example/mcp" }, "invalid_target"},
	} {
		r := good
		tc.mutate(&r)
		if _, err := s.Check(ctx, r); oauthCode(err) != tc.code {
			t.Errorf("%s: err = %v, want %s", name, err, tc.code)
		}
	}
	// Consent only for a workspace the user belongs to.
	if _, err := s.Approve(ctx, userID, "00000000-0000-0000-0000-000000000000", good); !errors.Is(err, ErrNotMember) {
		t.Errorf("foreign workspace: err = %v, want ErrNotMember", err)
	}
}

func TestCodeExchangeIsSingleUseAndBound(t *testing.T) {
	s, userID, workspaceID, clientID, code := setup(t)
	ctx := context.Background()
	res := "https://shiplog.example/mcp"

	// A wrong verifier fails and spends the code.
	if _, err := s.ExchangeCode(ctx, code, clientID, redirect, verifier[:42]+"Y", res); oauthCode(err) != "invalid_grant" {
		t.Fatalf("wrong verifier: %v", err)
	}
	if _, err := s.ExchangeCode(ctx, code, clientID, redirect, verifier, res); oauthCode(err) != "invalid_grant" {
		t.Fatalf("spent code redeemed: %v", err)
	}

	for name, tc := range map[string]struct{ client, redirect, resource, want string }{
		"other client":   {"other", redirect, res, "invalid_grant"},
		"other redirect": {clientID, redirect + "/x", res, "invalid_grant"},
		"other resource": {clientID, redirect, "https://evil.example/mcp", "invalid_target"},
	} {
		c := approve(t, s, userID, workspaceID, clientID)
		if _, err := s.ExchangeCode(ctx, c, tc.client, tc.redirect, verifier, tc.resource); oauthCode(err) != tc.want {
			t.Errorf("%s: err = %v, want %s", name, err, tc.want)
		}
	}

	tok, err := s.ExchangeCode(ctx, approve(t, s, userID, workspaceID, clientID), clientID, redirect, verifier, res)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := s.Authenticate(ctx, tok.AccessToken)
	if err != nil || subject != userID+"/"+workspaceID {
		t.Fatalf("authenticate = %q, %v", subject, err)
	}
}

func TestRefreshRotationAndReuseDetection(t *testing.T) {
	s, _, _, clientID, code := setup(t)
	ctx := context.Background()
	first, err := s.ExchangeCode(ctx, code, clientID, redirect, verifier, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Refresh(ctx, first.RefreshToken, clientID, "")
	if err != nil {
		t.Fatal(err)
	}
	if second.RefreshToken == first.RefreshToken || second.AccessToken == first.AccessToken {
		t.Fatal("refresh must rotate both tokens")
	}
	if _, err := s.Authenticate(ctx, first.AccessToken); !errors.Is(err, mcp.ErrInvalidToken) {
		t.Errorf("replaced access token still works: %v", err)
	}
	if _, err := s.Authenticate(ctx, second.AccessToken); err != nil {
		t.Fatalf("new access token: %v", err)
	}
	if _, err := s.Refresh(ctx, second.RefreshToken, "other-client", ""); oauthCode(err) != "invalid_grant" {
		t.Errorf("refresh by another client: %v", err)
	}

	// Replaying the rotated-away token revokes the whole grant.
	if _, err := s.Refresh(ctx, first.RefreshToken, clientID, ""); oauthCode(err) != "invalid_grant" {
		t.Fatalf("reused refresh token accepted: %v", err)
	}
	if _, err := s.Refresh(ctx, second.RefreshToken, clientID, ""); oauthCode(err) != "invalid_grant" {
		t.Error("grant survived refresh token reuse")
	}
	if _, err := s.Authenticate(ctx, second.AccessToken); !errors.Is(err, mcp.ErrInvalidToken) {
		t.Error("access token survived refresh token reuse")
	}
}

func TestAudienceAndRevocation(t *testing.T) {
	s, userID, _, clientID, code := setup(t)
	ctx := context.Background()
	tok, err := s.ExchangeCode(ctx, code, clientID, redirect, verifier, "https://shiplog.example/mcp/")
	if err != nil {
		t.Fatal(err)
	}
	// The same database behind another public URL is another resource.
	other := New(s.pool, "https://other.example")
	if _, err := other.Authenticate(ctx, tok.AccessToken); !errors.Is(err, mcp.ErrInvalidToken) {
		t.Errorf("token accepted by another resource: %v", err)
	}
	if _, err := other.Refresh(ctx, tok.RefreshToken, clientID, ""); oauthCode(err) != "invalid_grant" {
		t.Errorf("refresh accepted by another resource: %v", err)
	}
	if _, err := s.Refresh(ctx, tok.RefreshToken, clientID, "https://other.example/mcp"); oauthCode(err) != "invalid_target" {
		t.Errorf("refresh for another resource: %v", err)
	}

	grants, err := s.Grants(ctx, userID)
	if err != nil || len(grants) != 1 || grants[0].ClientName != "ChatGPT" || grants[0].RedirectHost != "chatgpt.com" {
		t.Fatalf("grants = %+v, %v", grants, err)
	}
	if err := s.Revoke(ctx, tok.RefreshToken, clientID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, tok.AccessToken); !errors.Is(err, mcp.ErrInvalidToken) {
		t.Error("access token survived revocation")
	}
	if grants, _ := s.Grants(ctx, userID); len(grants) != 0 {
		t.Errorf("grant listed after revocation: %+v", grants)
	}
}
