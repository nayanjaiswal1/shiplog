// Package config reads shiplog's settings from the environment.
package config

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nayanjaiswal1/kit/envconf"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/setup"
)

// Config is the server configuration.
type Config struct {
	DatabaseURL string
	Addr        string // listen address, e.g. 127.0.0.1:8080
	PublicURL   string // the browser-facing origin (the Next.js app)
	// TrustedProxies are the CIDRs of the ingress/proxies in front of the
	// API; X-Forwarded-For is believed only from them (rate limits key on it).
	TrustedProxies        []string
	JWTSecret             string
	JWTSecretPrevious     string
	CookieSecret          string
	EncryptionKey         string
	EncryptionKeyPrevious string
	GitHubClientID        string
	GitHubClientSecret    string
	GitHubAPIURL          string
	// GitHub App: workspaces link installations and sync with installation
	// tokens. All four are set together, or none (syncs use user tokens).
	GitHubAppID            int64
	GitHubAppSlug          string
	GitHubAppPrivateKey    string
	GitHubAppWebhookSecret string
	Dev                    bool
	AccessTTL              time.Duration
	RefreshTTL             time.Duration

	// Live browser agent. Any provider: "anthropic" (native browser tool) or
	// "openai" (any OpenAI-compatible API: OpenAI, Gemini, Groq, DeepSeek,
	// Mistral, OpenRouter, Ollama, vLLM). Without credentials live sessions are
	// off; saved tests still replay, since replays make no model calls.
	AgentProvider   string
	AgentAPIKey     string
	AgentBaseURL    string
	AgentModel      string
	AgentEffort     string
	AgentSlots      int
	AgentPerUser    int
	AgentMaxTokens  int
	AgentAllowHosts []string
	AgentWorker     bool
	ChromePath      string
	ChromeNoSandbox bool
	// Sync job workers in this process (0: none, run workers elsewhere) and
	// how stale an App-linked project may get before a full sync is queued.
	SyncWorkers    int
	ReconcileEvery time.Duration
	// BrowserURL is the headless Chrome DevTools address for AI test runs; empty turns them off.
	BrowserURL string
	// Tasks (milestone 3): the default and ceiling of a task's memory and
	// disk, and how many tasks a person may have queued when no task limit
	// says otherwise.
	TaskInstance  plan.Instance
	TaskMaxQueued int
	// InstallAdmins (milestone 4) are the numeric GitHub account ids that
	// may create, edit and delete install runners. Ids, not logins: a login
	// can be renamed and then registered by someone else.
	InstallAdmins []int64
	// PRCheckInterval (milestone 5) is how often open PRs are listed for PR
	// previews, for installs without webhooks; 0 turns the check off.
	PRCheckInterval time.Duration
	// SetupToken (milestone 7) opens the first-run setup page while GitHub
	// is not configured: the page creates the GitHub App with it.
	SetupToken string
}

// Load reads and validates the environment, reporting every problem at once.
func Load() (*Config, error) {
	var r envconf.Reader
	c := &Config{
		DatabaseURL:           r.Required("SHIPLOG_DATABASE_URL"),
		Addr:                  r.String("SHIPLOG_ADDR", "127.0.0.1:8080"),
		PublicURL:             strings.TrimRight(r.String("SHIPLOG_PUBLIC_URL", ""), "/"),
		TrustedProxies:        splitList(r.String("SHIPLOG_TRUSTED_PROXIES", "")),
		JWTSecret:             r.Required("SHIPLOG_JWT_SECRET"),
		JWTSecretPrevious:     r.String("SHIPLOG_JWT_SECRET_PREVIOUS", ""),
		CookieSecret:          r.Required("SHIPLOG_COOKIE_SECRET"),
		EncryptionKey:         r.Required("SHIPLOG_ENCRYPTION_KEY"),
		EncryptionKeyPrevious: r.String("SHIPLOG_ENCRYPTION_KEY_PREVIOUS", ""),
		GitHubClientID:        r.String("SHIPLOG_GITHUB_CLIENT_ID", ""),
		GitHubClientSecret:    r.String("SHIPLOG_GITHUB_CLIENT_SECRET", ""),
		GitHubAPIURL:          strings.TrimRight(r.String("SHIPLOG_GITHUB_API_URL", "https://api.github.com"), "/"),
		GitHubAppID:           int64(r.Int("SHIPLOG_GITHUB_APP_ID", 0)),
		GitHubAppSlug:         r.String("SHIPLOG_GITHUB_APP_SLUG", ""),
		// Env files hold the PEM on one line with literal \n.
		GitHubAppPrivateKey:    strings.ReplaceAll(r.String("SHIPLOG_GITHUB_APP_PRIVATE_KEY", ""), `\n`, "\n"),
		GitHubAppWebhookSecret: r.String("SHIPLOG_GITHUB_APP_WEBHOOK_SECRET", ""),
		BrowserURL:             r.String("SHIPLOG_BROWSER_URL", ""),
		Dev:                    r.Bool("SHIPLOG_DEV"),
		AccessTTL:              r.Duration("SHIPLOG_ACCESS_TTL", 15*time.Minute),
		RefreshTTL:             r.Duration("SHIPLOG_REFRESH_TTL", 30*24*time.Hour),
		AgentProvider:          r.String("SHIPLOG_AGENT_PROVIDER", "anthropic"),
		AgentAPIKey:            r.String("SHIPLOG_AGENT_API_KEY", ""),
		AgentBaseURL:           strings.TrimRight(r.String("SHIPLOG_AGENT_BASE_URL", ""), "/"),
		AgentModel:             r.String("SHIPLOG_AGENT_MODEL", ""),
		AgentEffort:            r.String("SHIPLOG_AGENT_EFFORT", "medium"),
		AgentSlots:             r.Int("SHIPLOG_AGENT_SLOTS", 4),
		AgentPerUser:           r.Int("SHIPLOG_AGENT_SESSIONS_PER_USER", 1),
		AgentMaxTokens:         r.Int("SHIPLOG_AGENT_MAX_TOKENS", 3_000_000),
		AgentAllowHosts:        splitList(r.String("SHIPLOG_AGENT_ALLOW_HOSTS", "")),
		AgentWorker:            r.String("SHIPLOG_AGENT_WORKER", "1") != "0",
		SyncWorkers:            r.Int("SHIPLOG_SYNC_WORKERS", 4),
		ReconcileEvery:         r.Duration("SHIPLOG_RECONCILE_EVERY", 6*time.Hour),
		ChromePath:             r.String("SHIPLOG_CHROME_PATH", ""),
		ChromeNoSandbox:        r.Bool("SHIPLOG_CHROME_NO_SANDBOX"),
		TaskInstance: plan.Instance{
			MemoryMiB:    r.Int("SHIPLOG_TASK_DEFAULT_MEMORY_MIB", 4096),
			MaxMemoryMiB: r.Int("SHIPLOG_TASK_MAX_MEMORY_MIB", 8192),
			DiskMiB:      r.Int("SHIPLOG_TASK_DEFAULT_DISK_MIB", 10240),
			MaxDiskMiB:   r.Int("SHIPLOG_TASK_MAX_DISK_MIB", 20480),
			IdleMinutes:  r.Int("SHIPLOG_TASK_IDLE_MINUTES", 30),
		},
		TaskMaxQueued:   r.Int("SHIPLOG_TASK_MAX_QUEUED", 20),
		InstallAdmins:   installAdmins(&r, r.String("SHIPLOG_INSTALL_ADMINS", "")),
		PRCheckInterval: prCheckInterval(&r, r.String("SHIPLOG_PR_CHECK_INTERVAL", "1m")),
		SetupToken:      r.String("SHIPLOG_SETUP_TOKEN", ""),
	}
	c.validateTasks(&r)
	switch c.AgentProvider {
	case "anthropic":
		if c.AgentAPIKey == "" {
			c.AgentAPIKey = r.String("ANTHROPIC_API_KEY", "")
		}
		if c.AgentModel == "" {
			c.AgentModel = "claude-opus-5-5"
		}
	case "openai":
		if c.AgentAPIKey == "" {
			c.AgentAPIKey = r.String("OPENAI_API_KEY", "")
		}
		if c.AgentBaseURL == "" {
			c.AgentBaseURL = "https://api.openai.com/v1"
		}
		if c.AgentModel == "" && c.AgentEnabled() {
			r.Fail("SHIPLOG_AGENT_MODEL is required with SHIPLOG_AGENT_PROVIDER=openai")
		}
	default:
		r.Fail("SHIPLOG_AGENT_PROVIDER must be anthropic or openai (any OpenAI-compatible API)")
	}
	if c.AgentBaseURL != "" {
		if u, err := url.Parse(c.AgentBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			r.Fail("SHIPLOG_AGENT_BASE_URL must be an absolute http(s) URL")
		}
	}
	switch c.AgentEffort {
	case "low", "medium", "high", "xhigh", "max":
	default:
		r.Fail("SHIPLOG_AGENT_EFFORT must be low, medium, high, xhigh or max")
	}
	if c.AgentSlots < 1 || c.AgentSlots > 256 || c.AgentPerUser < 1 || c.AgentMaxTokens < 10_000 {
		r.Fail("SHIPLOG_AGENT_SLOTS (1-256), SHIPLOG_AGENT_SESSIONS_PER_USER (>=1) and SHIPLOG_AGENT_MAX_TOKENS (>=10000) are out of range")
	}
	if c.SyncWorkers < 0 || c.SyncWorkers > 64 || c.ReconcileEvery < 10*time.Minute {
		r.Fail("SHIPLOG_SYNC_WORKERS must be 0-64 and SHIPLOG_RECONCILE_EVERY at least 10m")
	}
	if (c.GitHubClientID == "") != (c.GitHubClientSecret == "") {
		r.Fail("SHIPLOG_GITHUB_CLIENT_ID and SHIPLOG_GITHUB_CLIENT_SECRET must be set together")
	}
	if set := []bool{c.GitHubAppID != 0, c.GitHubAppSlug != "", c.GitHubAppPrivateKey != "", c.GitHubAppWebhookSecret != ""}; set[0] != set[1] || set[0] != set[2] || set[0] != set[3] {
		r.Fail("SHIPLOG_GITHUB_APP_ID, _SLUG, _PRIVATE_KEY and _WEBHOOK_SECRET must be set together")
	}
	if c.GitHubAppID < 0 || (c.GitHubAppSlug != "" && !appSlugRE.MatchString(c.GitHubAppSlug)) {
		r.Fail("SHIPLOG_GITHUB_APP_ID must be positive and SHIPLOG_GITHUB_APP_SLUG the app's URL name")
	}
	c.validatePublicURL(&r)
	for _, cidr := range c.TrustedProxies {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			r.Fail("SHIPLOG_TRUSTED_PROXIES: %q is not a CIDR (e.g. 10.0.0.0/8)", cidr)
		}
	}
	if c.SetupToken != "" && len(c.SetupToken) < setup.MinTokenLen {
		r.Fail("SHIPLOG_SETUP_TOKEN must be at least %d characters", setup.MinTokenLen)
	}
	// With a setup token the GitHub App can come from the setup page
	// (install_github_app) instead of the environment.
	if c.GitHubClientID == "" && !c.Dev && c.SetupToken == "" {
		r.Fail("SHIPLOG_GITHUB_CLIENT_ID/SECRET are required unless SHIPLOG_SETUP_TOKEN is set (first-run setup page) or SHIPLOG_DEV=1 (local dev login via gh)")
	}
	return c, r.Err()
}

// prCheckInterval reads SHIPLOG_PR_CHECK_INTERVAL: "0" turns the check off,
// anything else is a duration of at least 30 seconds.
func prCheckInterval(r *envconf.Reader, v string) time.Duration {
	if v = strings.TrimSpace(v); v == "0" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 30*time.Second {
		r.Fail("SHIPLOG_PR_CHECK_INTERVAL must be 0 (off) or a duration of at least 30s, such as 1m")
		return 0
	}
	return d
}

// validatePublicURL checks the one origin every external URL derives from:
// the OAuth callback, the MCP resource and OAuth issuer, and the GitHub App's
// setup and webhook URLs. A server bound beyond loopback is hosted: it must
// name its URL, and anything but a loopback URL must be https, so cookies are
// Secure and OAuth redirects cannot be read on the wire.
func (c *Config) validatePublicURL(r *envconf.Reader) {
	if c.PublicURL == "" {
		if !IsLoopbackAddr(c.Addr) {
			r.Fail("SHIPLOG_PUBLIC_URL is required when SHIPLOG_ADDR is not loopback (the https URL users open)")
			return
		}
		c.PublicURL = "http://localhost:3000"
	}
	u, err := url.Parse(c.PublicURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		r.Fail("SHIPLOG_PUBLIC_URL must be an origin like https://shiplog.example.com (no path)")
		return
	}
	if u.Scheme != "https" && !IsLoopbackHost(u.Hostname()) {
		r.Fail("SHIPLOG_PUBLIC_URL must be https unless it is a loopback URL")
	}
}

// taskMemoryCeiling is the largest memory a task may hold (the tasks table's
// memory_mib check).
const taskMemoryCeiling = 16777216

// validateTasks checks the task defaults and ceilings; a bad value stops the
// API at start.
func (c *Config) validateTasks(r *envconf.Reader) {
	if err := c.TaskInstance.Check(); err != nil {
		r.Fail("SHIPLOG_TASK_DEFAULT_MEMORY_MIB, _MAX_MEMORY_MIB, _DEFAULT_DISK_MIB, _MAX_DISK_MIB, _IDLE_MINUTES: %v", err)
	}
	if c.TaskInstance.MaxMemoryMiB > taskMemoryCeiling {
		r.Fail("SHIPLOG_TASK_MAX_MEMORY_MIB must be at most %d", taskMemoryCeiling)
	}
	if c.TaskMaxQueued < 0 || c.TaskMaxQueued > 1000 {
		r.Fail("SHIPLOG_TASK_MAX_QUEUED must be between 0 and 1000")
	}
}

// installAdmins reads SHIPLOG_INSTALL_ADMINS: a comma list of numeric
// GitHub account ids (users.github_id); anything else stops the API.
func installAdmins(r *envconf.Reader, raw string) []int64 {
	out := []int64{}
	for _, v := range splitList(raw) {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			r.Fail("SHIPLOG_INSTALL_ADMINS: %q is not a numeric GitHub account id", v)
			continue
		}
		out = append(out, id)
	}
	return out
}

var appSlugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)

// AppEnabled reports whether the GitHub App is configured.
func (c *Config) AppEnabled() bool { return c.GitHubAppID != 0 }

// GitHubWebURL is the github.com origin matching GitHubAPIURL (GitHub
// Enterprise Server serves the API under /api/v3).
func (c *Config) GitHubWebURL() string {
	if c.GitHubAPIURL == "https://api.github.com" {
		return "https://github.com"
	}
	return strings.TrimSuffix(c.GitHubAPIURL, "/api/v3")
}

// AgentEnabled reports whether live agent sessions can run: a key is set, or
// an OpenAI-compatible server other than OpenAI's (a local model) is named.
func (c *Config) AgentEnabled() bool {
	if c.AgentAPIKey != "" {
		return true
	}
	return c.AgentProvider == "openai" && c.AgentBaseURL != "https://api.openai.com/v1"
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

// IsLoopbackHost reports whether a URL host name is loopback: a loopback IP,
// localhost, or any *.localhost name (RFC 6761; browsers resolve it to
// 127.0.0.1, which is how local previews are served). Listen addresses keep
// the strict IsLoopbackAddr, since the OS resolver decides where they bind.
func IsLoopbackHost(host string) bool {
	return IsLoopbackAddr(host) || strings.HasSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".localhost")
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

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
