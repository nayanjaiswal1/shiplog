package github

import (
	"context"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// App acts as a GitHub App: it signs App JWTs with the private key and mints
// installation access tokens, cached until shortly before they expire.
//
// ponytail: the token cache is per process; each replica mints its own
// tokens, which GitHub allows. Share it (Redis) only if minting shows up in
// rate limits.
type App struct {
	id   int64
	key  *rsa.PrivateKey
	base string

	mu     sync.Mutex
	tokens map[int64]installToken
	now    func() time.Time
}

type installToken struct {
	value   string
	expires time.Time
}

// tokenMargin is how long before expiry a cached token is replaced.
const tokenMargin = 5 * time.Minute

// NewApp parses the PEM private key of App id; base is the REST API URL.
func NewApp(base string, id int64, privateKeyPEM []byte) (*App, error) {
	key, err := jwt.ParseRSAPrivateKeyFromPEM(privateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("github: app private key: %w", err)
	}
	return &App{id: id, key: key, base: strings.TrimRight(base, "/"), tokens: map[int64]installToken{}, now: time.Now}, nil
}

// jwt signs a short-lived App JWT. iat is backdated for clock drift.
func (a *App) jwt() (string, error) {
	now := a.now()
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    strconv.FormatInt(a.id, 10),
		IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
		ExpiresAt: jwt.NewNumericDate(now.Add(9 * time.Minute)),
	})
	s, err := t.SignedString(a.key)
	if err != nil {
		return "", fmt.Errorf("github: sign app jwt: %w", err)
	}
	return s, nil
}

func (a *App) appClient() (*Client, error) {
	tok, err := a.jwt()
	if err != nil {
		return nil, err
	}
	return New(a.base, tok), nil
}

// Installation is GET /app/installations/{id}.
type Installation struct {
	ID      int64 `json:"id"`
	Account struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"` // "User" or "Organization"
	} `json:"account"`
	SuspendedAt *time.Time `json:"suspended_at"`
}

// Installation looks up one installation of this App.
func (a *App) Installation(ctx context.Context, id int64) (Installation, error) {
	c, err := a.appClient()
	if err != nil {
		return Installation{}, err
	}
	var in Installation
	if _, err := c.Get(ctx, "/app/installations/"+strconv.FormatInt(id, 10), "", &in); err != nil {
		return Installation{}, fmt.Errorf("github: installation %d: %w", id, err)
	}
	return in, nil
}

// Client returns an API client acting as installation id.
func (a *App) Client(ctx context.Context, id int64) (*Client, error) {
	tok, err := a.token(ctx, id)
	if err != nil {
		return nil, err
	}
	return New(a.base, tok), nil
}

func (a *App) token(ctx context.Context, id int64) (string, error) {
	a.mu.Lock()
	t, ok := a.tokens[id]
	a.mu.Unlock()
	if ok && a.now().Add(tokenMargin).Before(t.expires) {
		return t.value, nil
	}
	c, err := a.appClient()
	if err != nil {
		return "", err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := c.Post(ctx, "/app/installations/"+strconv.FormatInt(id, 10)+"/access_tokens", &out); err != nil {
		return "", fmt.Errorf("github: installation %d token: %w", id, err)
	}
	if out.Token == "" {
		return "", errors.New("github: installation token response had no token")
	}
	a.mu.Lock()
	a.tokens[id] = installToken{value: out.Token, expires: out.ExpiresAt}
	a.mu.Unlock()
	return out.Token, nil
}

// Forget drops the cached token of an installation (deleted or suspended).
func (a *App) Forget(id int64) {
	a.mu.Lock()
	delete(a.tokens, id)
	a.mu.Unlock()
}

// ValidWebhook checks GitHub's X-Hub-Signature-256 header ("sha256=<hex>")
// against body, in constant time.
func ValidWebhook(secret string, body []byte, header string) bool {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok || secret == "" {
		return false
	}
	sig, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}
