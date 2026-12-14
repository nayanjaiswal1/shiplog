// Package config reads shiplog's settings from the environment.
package config

import (
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/pkg/envconf"
)

// Config is the server configuration.
type Config struct {
	DatabaseURL           string
	Addr                  string // listen address, e.g. 127.0.0.1:8080
	PublicURL             string // the browser-facing origin (the Next.js app)
	JWTSecret             string
	JWTSecretPrevious     string
	CookieSecret          string
	EncryptionKey         string
	EncryptionKeyPrevious string
	GitHubClientID        string
	GitHubClientSecret    string
	GitHubAPIURL          string
	// BrowserURL is the headless Chrome DevTools address for AI testing; empty turns it off.
	BrowserURL string
	Dev        bool
	AccessTTL  time.Duration
	RefreshTTL time.Duration
}

// Load reads and validates the environment, reporting every problem at once.
func Load() (*Config, error) {
	var r envconf.Reader
	c := &Config{
		DatabaseURL:           r.Required("SHIPLOG_DATABASE_URL"),
		Addr:                  r.String("SHIPLOG_ADDR", "127.0.0.1:8080"),
		PublicURL:             strings.TrimRight(r.String("SHIPLOG_PUBLIC_URL", "http://localhost:3000"), "/"),
		JWTSecret:             r.Required("SHIPLOG_JWT_SECRET"),
		JWTSecretPrevious:     r.String("SHIPLOG_JWT_SECRET_PREVIOUS", ""),
		CookieSecret:          r.Required("SHIPLOG_COOKIE_SECRET"),
		EncryptionKey:         r.Required("SHIPLOG_ENCRYPTION_KEY"),
		EncryptionKeyPrevious: r.String("SHIPLOG_ENCRYPTION_KEY_PREVIOUS", ""),
		GitHubClientID:        r.String("SHIPLOG_GITHUB_CLIENT_ID", ""),
		GitHubClientSecret:    r.String("SHIPLOG_GITHUB_CLIENT_SECRET", ""),
		GitHubAPIURL:          strings.TrimRight(r.String("SHIPLOG_GITHUB_API_URL", "https://api.github.com"), "/"),
		BrowserURL:            r.String("SHIPLOG_BROWSER_URL", ""),
		Dev:                   r.Bool("SHIPLOG_DEV"),
		AccessTTL:             r.Duration("SHIPLOG_ACCESS_TTL", 15*time.Minute),
		RefreshTTL:            r.Duration("SHIPLOG_REFRESH_TTL", 30*24*time.Hour),
	}
	if (c.GitHubClientID == "") != (c.GitHubClientSecret == "") {
		r.Fail("SHIPLOG_GITHUB_CLIENT_ID and SHIPLOG_GITHUB_CLIENT_SECRET must be set together")
	}
	if u, err := url.Parse(c.PublicURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		r.Fail("SHIPLOG_PUBLIC_URL must be an absolute http(s) URL")
	}
	if c.GitHubClientID == "" && !c.Dev {
		r.Fail("SHIPLOG_GITHUB_CLIENT_ID/SECRET are required unless SHIPLOG_DEV=1 (local dev login via gh)")
	}
	return c, r.Err()
}

// SecureCookies is true when the app is served over HTTPS.
func (c *Config) SecureCookies() bool { return strings.HasPrefix(c.PublicURL, "https://") }

// OAuthEnabled reports whether GitHub OAuth sign-in is configured.
func (c *Config) OAuthEnabled() bool { return c.GitHubClientID != "" }

// DevLoginEnabled allows signing in with the local `gh auth token` only when
// OAuth is not configured, SHIPLOG_DEV=1 and the server listens on loopback,
// so it can never be reached from another machine.
func (c *Config) DevLoginEnabled() bool {
	return !c.OAuthEnabled() && c.Dev && IsLoopbackAddr(c.Addr)
}

// IsLoopbackAddr reports whether a host:port (or bare host) is loopback.
func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
