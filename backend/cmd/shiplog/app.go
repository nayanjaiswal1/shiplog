package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"
	ghoauth "golang.org/x/oauth2/github"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/kit/mcp"
	"github.com/nayanjaiswal1/kit/middleware"
	"github.com/nayanjaiswal1/kit/oauth"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/agent"
	"github.com/nayanjaiswal1/shiplog/backend/internal/api"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/agents"
	"github.com/nayanjaiswal1/shiplog/backend/internal/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider/ghprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/mcpauth"
	"github.com/nayanjaiswal1/shiplog/backend/internal/mcptools"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/qa"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ratelimit"
	"github.com/nayanjaiswal1/shiplog/backend/internal/releasenotes"
	"github.com/nayanjaiswal1/shiplog/backend/internal/report"
	"github.com/nayanjaiswal1/shiplog/backend/internal/setup"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
	"github.com/nayanjaiswal1/shiplog/backend/internal/tasks"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

type app struct {
	cfg      *config.Config
	pool     *pgxpool.Pool
	sessions *auth.Sessions
	oauth    *oauth.Flow
	users    *users.Service
	ws       *workspaces.Service
	wsAPI    *workspaces.Handler
	projects *api.Handler
	syncer   *ghsync.Syncer
	queue    *jobs.Queue
	webhook  *ghsync.Webhook
	qa       *qa.Service
	mcp      *mcp.Server
	mcpAuth  *mcpauth.Service
	agent    *agent.Handler
	tasks    *tasks.Service
	setup    *setup.Handler
	// restart is signalled when the GitHub App was stored while in setup
	// mode: run shuts the server down and builds the app again.
	restart  chan struct{}
	stop     context.CancelFunc // ends background work
	bg       sync.WaitGroup
	draining atomic.Bool // SIGTERM received: /readyz fails so traffic moves away
}

func newApp(ctx context.Context) (*app, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if !cfg.Dev {
		// One JSON object per line for the log collector; text stays for local dev.
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(ctx, pool, db.MigrateConfig{FS: migrations.FS, Table: "schema_migrations", LockID: 0x5348_4950}); err != nil {
		pool.Close()
		return nil, err
	}
	// kit's session tables; 001_init.sql already created them, so this records the baseline.
	if err := auth.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	vault, err := secrets.New(cfg.EncryptionKey, cfg.EncryptionKeyPrevious)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("encryption key: %w", err)
	}
	sessions, err := auth.New(auth.Config{
		JWTSecret: cfg.JWTSecret, JWTSecretPrevious: cfg.JWTSecretPrevious, CookieSecret: cfg.CookieSecret,
		AccessTTL: cfg.AccessTTL, RefreshTTL: cfg.RefreshTTL, ReuseGrace: 30 * time.Second,
		SecureCookies: cfg.SecureCookies(), RefreshTable: "refresh_tokens",
	}, pool)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("sessions: %w", err)
	}
	setupStore := setup.NewStore(pool, vault)
	source, stored, err := resolveGitHub(ctx, cfg, setupStore)
	if err != nil {
		pool.Close()
		return nil, err
	}
	us := users.New(pool, vault, cfg.GitHubAPIURL)
	var ghApp *github.App
	if cfg.AppEnabled() {
		if ghApp, err = github.NewApp(cfg.GitHubAPIURL, cfg.GitHubAppID, []byte(cfg.GitHubAppPrivateKey)); err != nil {
			pool.Close()
			return nil, fmt.Errorf("SHIPLOG_GITHUB_APP_PRIVATE_KEY: %w", err)
		}
	}
	ws := workspaces.New(pool, us, ghApp)
	store := projects.NewStore(pool)
	syncer := ghsync.New(pool, ws, store)
	queue := jobs.New(pool, cfg.SyncWorkers)
	syncer.Register(queue)
	tester := qa.New(pool, us, vault, cfg.BrowserURL)
	reports := report.New(pool)
	notes := releasenotes.New(releasenotes.Config{
		Pool: pool, Workspaces: ws, Projects: store, Reports: reports, WebURL: cfg.GitHubWebURL(),
		Provider: aiProvider(cfg, us), Syncing: syncer.Syncing,
	})
	notes.Register(queue)
	mcpAuth := mcpauth.New(pool, cfg.PublicURL)
	taskService := tasks.New(pool, vault, ws, store, agents.All(),
		tasks.Options{Instance: cfg.TaskInstance, MaxQueued: cfg.TaskMaxQueued, InstallAdmins: cfg.InstallAdmins,
			Git: ghprovider.NewFactory(ghApp, ws.Installation, cfg.GitHubWebURL()), PublicURL: cfg.PublicURL, GitHubWebURL: cfg.GitHubWebURL()})
	taskService.Register(queue)
	a := &app{
		cfg: cfg, pool: pool, sessions: sessions, users: us, ws: ws, syncer: syncer, queue: queue, qa: tester, mcpAuth: mcpAuth,
		projects: &api.Handler{Projects: store, Workspaces: ws, Sync: syncer, Reports: reports, Users: us, QA: tester, Notes: notes},
		wsAPI:    &workspaces.Handler{S: ws},
		tasks:    taskService,
		mcp: &mcp.Server{
			Name: "shiplog", Version: version, Instructions: mcptools.Instructions,
			Tools: mcptools.Tools(store, reports, ws, notes, taskService), Prompts: mcptools.Prompts(),
			// OAuth access tokens (remote clients) or personal tokens; both
			// resolve to "<user id>/<workspace id>".
			Authenticate: func(ctx context.Context, token string) (string, error) {
				if strings.HasPrefix(token, mcpauth.AccessPrefix) {
					return mcpAuth.Authenticate(ctx, token)
				}
				return us.AuthenticateMCP(ctx, token)
			},
		},
	}
	a.restart = make(chan struct{}, 1)
	a.setup = &setup.Handler{
		Store: setupStore, Source: source, App: stored, SetupMode: source == setup.SourceMissing && !cfg.DevLoginEnabled(),
		Token: cfg.SetupToken, PublicURL: cfg.PublicURL, Webhooks: webhooksReachable(cfg.PublicURL), SecureCookies: cfg.SecureCookies(),
		GitHubWebURL: cfg.GitHubWebURL(), GitHubAPIURL: cfg.GitHubAPIURL, AppEnabled: cfg.AppEnabled(), AppSlug: cfg.GitHubAppSlug,
		TaskMemoryMiB: cfg.TaskInstance.MemoryMiB, Workspaces: ws, Tasks: taskService,
		Restart: func() {
			select {
			case a.restart <- struct{}{}:
			default:
			}
		},
	}
	if cfg.AppEnabled() {
		a.wsAPI.App = workspaces.AppInfo{WebURL: cfg.GitHubWebURL(), Slug: cfg.GitHubAppSlug}
		a.webhook = &ghsync.Webhook{Pool: pool, Secret: cfg.GitHubAppWebhookSecret, WS: ws}
	}
	a.agent = newAgent(cfg, pool, us)
	if cfg.OAuthEnabled() {
		a.oauth = oauth.New(oauth.Config{
			Provider: "github",
			OAuth2: &oauth2.Config{
				ClientID: cfg.GitHubClientID, ClientSecret: cfg.GitHubClientSecret, Endpoint: ghoauth.Endpoint,
				// repo: read private repos' PRs, tags, issues and runs (GitHub has no read-only repo
				// scope). read:org: confirm an installer administers the org the App is installed on.
				Scopes:      []string{"repo", "read:user", "read:org"},
				RedirectURL: cfg.PublicURL + "/api/auth/github/callback",
			},
			FrontendURL: cfg.PublicURL, SecureCookies: cfg.SecureCookies(), ExchangeTable: "oauth_exchanges",
		}, pool, sessions, func(ctx context.Context, t *oauth2.Token) (string, error) {
			return us.UpsertFromToken(ctx, t.AccessToken)
		})
	}
	return a, nil
}

// resolveGitHub decides once, after migrations, where GitHub's settings
// come from (contracts m7 §3.1): the SHIPLOG_GITHUB_* environment, else the
// App the setup page stored, which fills cfg before anything reads it, else
// none (setup mode). The person who made a stored App on their own account
// becomes an install admin (§3.4).
func resolveGitHub(ctx context.Context, cfg *config.Config, store *setup.Store) (string, *setup.StoredApp, error) {
	if cfg.GitHubClientID != "" {
		return setup.SourceEnv, nil, nil
	}
	app, err := store.Load(ctx)
	if err != nil {
		return "", nil, err
	}
	if app == nil {
		return setup.SourceMissing, nil, nil
	}
	cfg.GitHubClientID, cfg.GitHubClientSecret = app.ClientID, app.ClientSecret
	cfg.GitHubAppID, cfg.GitHubAppSlug = app.AppID, app.Slug
	cfg.GitHubAppPrivateKey, cfg.GitHubAppWebhookSecret = app.PrivateKey, app.WebhookSecret
	if app.OwnerType == "User" && !slices.Contains(cfg.InstallAdmins, app.OwnerID) {
		cfg.InstallAdmins = append(cfg.InstallAdmins, app.OwnerID)
	}
	return setup.SourceStored, app, nil
}

// webhooksReachable: GitHub can deliver webhooks only to an https URL that
// is not loopback; otherwise the setup page makes the App without one.
func webhooksReachable(publicURL string) bool {
	u, err := url.Parse(publicURL)
	return err == nil && u.Scheme == "https" && !config.IsLoopbackHost(u.Hostname())
}

// serverProvider is the AI provider configured for the whole server, nil
// without credentials.
func serverProvider(cfg *config.Config) agent.Provider {
	if !cfg.AgentEnabled() {
		return nil
	}
	switch cfg.AgentProvider {
	case "anthropic":
		opts := []option.RequestOption{option.WithAPIKey(cfg.AgentAPIKey)}
		if cfg.AgentBaseURL != "" {
			opts = append(opts, option.WithBaseURL(cfg.AgentBaseURL))
		}
		return &agent.AnthropicProvider{
			Client: anthropic.NewClient(opts...), Model: cfg.AgentModel, Effort: anthropic.OutputConfigEffort(cfg.AgentEffort),
		}
	case "openai":
		return &agent.OpenAIProvider{BaseURL: cfg.AgentBaseURL, APIKey: cfg.AgentAPIKey, Model: cfg.AgentModel}
	}
	return nil
}

// userProvider returns a user's own Anthropic model (Settings → AI
// testing), nil, nil when they saved no key.
func userProvider(cfg *config.Config, us *users.Service) func(ctx context.Context, userID string) (agent.Provider, error) {
	return func(ctx context.Context, userID string) (agent.Provider, error) {
		key, err := us.AnthropicKey(ctx, userID)
		if errors.Is(err, users.ErrNoAnthropicKey) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &agent.AnthropicProvider{Client: anthropic.NewClient(option.WithAPIKey(key)), Model: cfg.AgentModel, Effort: anthropic.OutputConfigEffort(cfg.AgentEffort)}, nil
	}
}

// aiProvider is the model AI text features use for a user: the server's
// (Anthropic or any OpenAI-compatible API), else the user's own key.
func aiProvider(cfg *config.Config, us *users.Service) func(ctx context.Context, userID string) (agent.Provider, error) {
	server, own := serverProvider(cfg), userProvider(cfg, us)
	return func(ctx context.Context, userID string) (agent.Provider, error) {
		if server != nil {
			return server, nil
		}
		return own(ctx, userID)
	}
}

// newAgent builds the browser agent on the configured AI provider. Without
// credentials live sessions are off, but saved tests still replay.
func newAgent(cfg *config.Config, pool *pgxpool.Pool, us *users.Service) *agent.Handler {
	m := agent.Model{Limits: agent.Limits{MaxTurns: 60, RunTime: 15 * time.Minute, MaxTokens: int64(cfg.AgentMaxTokens)}, Provider: serverProvider(cfg)}
	var deny []string
	if u, err := url.Parse(cfg.PublicURL); err == nil {
		deny = append(deny, u.Host, u.Hostname())
	}
	return &agent.Handler{
		M: agent.NewManager(agent.Config{
			ChromePath: cfg.ChromePath, NoSandbox: cfg.ChromeNoSandbox, AllowHosts: cfg.AgentAllowHosts, DenyHosts: deny,
			Slots: cfg.AgentSlots, PerUser: cfg.AgentPerUser, Idle: 10 * time.Minute, Glide: 450 * time.Millisecond, Model: m,
			// No server key: each user's own Anthropic key (Settings → AI testing).
			UserProvider: userProvider(cfg, us),
		}),
		Store: agent.NewStore(pool),
	}
}

// start runs the agent's idle reaper and, if enabled, its replay worker,
// the sync job workers and the reconcile loop; in setup mode also the watch
// for the stored GitHub App.
func (a *app) start(ctx context.Context) {
	ctx, a.stop = context.WithCancel(ctx)
	go a.agent.M.Reap(ctx)
	if a.cfg.AgentWorker {
		go a.agent.M.Work(ctx, a.agent.Store)
	}
	if a.cfg.SyncWorkers > 0 {
		a.bg.Go(func() { a.queue.Run(ctx) })
	}
	a.bg.Go(func() { a.syncer.Maintain(ctx, a.cfg.ReconcileEvery) })
	if a.cfg.PRCheckInterval > 0 {
		a.bg.Go(func() { a.tasks.CheckPRs(ctx, a.cfg.PRCheckInterval) })
	}
	if a.setup.SetupMode {
		a.bg.Go(func() { a.watchSetup(ctx) })
	}
}

// close stops background work; running sync jobs go back to the queue.
func (a *app) close() {
	if a.stop != nil {
		a.stop()
	}
	a.bg.Wait()
	a.agent.M.Shutdown()
	a.qa.Shutdown()
	a.pool.Close()
}

// setupLimit caps setup token guesses per client IP (contracts m7 §3.2).
var setupLimit = ratelimit.New(10, time.Minute)

// Per client IP limits on the unauthenticated endpoints. Remote MCP clients
// (claude.ai, ChatGPT) register and refresh for all their users from a few
// egress IPs, so the OAuth limits stop one abuser, not a busy client.
var (
	signInLimit   = ratelimit.New(30, time.Minute)   // GitHub sign-in redirect and callback, dev login
	registerLimit = ratelimit.New(100, time.Hour)    // dynamic client registration, under mcpauth's global hourly cap
	tokenLimit    = ratelimit.New(600, time.Minute)  // OAuth token and revoke
	webhookLimit  = ratelimit.New(3000, time.Minute) // GitHub's delivery IPs; signatures are checked after
	// Runners: one long poll at a time plus state reports and code downloads;
	// several runners may share one egress IP.
	runnerLimit = ratelimit.New(1200, time.Minute)
)

// runnerMaxBody fits the largest runner request: an agent message report of
// runnerapi.MaxAgentEvents events of up to MaxAgentEventBytes each (12.5 MiB
// with its JSON framing); a state report needs under 4 MiB.
const runnerMaxBody = 16 << 20

// healthRoutes serves only the probes, for the worker process.
func (a *app) healthRoutes() http.Handler {
	r := chi.NewRouter()
	a.health(r)
	return r
}

// health adds the probes: /livez answers while the process runs, /readyz
// while it can serve (database reachable, not shutting down).
func (a *app) health(r chi.Router) {
	r.Get("/livez", func(w http.ResponseWriter, _ *http.Request) {
		httputil.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version})
	})
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if a.draining.Load() {
			httputil.WriteError(w, http.StatusServiceUnavailable, "shutting down")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := a.pool.Ping(ctx); err != nil {
			httputil.WriteError(w, http.StatusServiceUnavailable, "database unavailable")
			return
		}
		httputil.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version})
	})
}

// accessLog writes one structured line per request (probes excluded).
func accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/livez" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		slog.Info("http", "method", r.Method, "path", r.URL.Path, "status", ww.Status(), "bytes", ww.BytesWritten(),
			"ms", time.Since(start).Milliseconds(), "ip", middleware.ClientIP(r), "request_id", chimw.GetReqID(r.Context()))
	})
}

func (a *app) routes() http.Handler {
	r := chi.NewRouter()
	// config.Load checked the CIDRs, so RealIP cannot fail here.
	realIP, _ := middleware.RealIP(a.cfg.TrustedProxies)
	r.Use(middleware.RequestID, realIP, accessLog, chimw.Recoverer, middleware.SecureHeaders)
	a.health(r)
	if a.webhook != nil {
		// Outside the 1 MiB JSON-API limit: GitHub payloads reach 25 MiB.
		r.With(webhookLimit.Middleware, middleware.MaxBody(ghsync.MaxWebhookBody)).Post("/api/github/webhook", a.webhook.ServeHTTP)
	}
	// Runners authenticate with their own token, not a session, so they sit
	// outside the session and CSRF group.
	r.Group(func(r chi.Router) {
		r.Use(runnerLimit.Middleware, middleware.MaxBody(runnerMaxBody), middleware.RequireJSON)
		a.tasks.RunnerRoutes(r)
	})
	// OAuth for remote MCP clients: token requests are form-encoded, so outside RequireJSON.
	r.Group(func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			register, token := registerLimit.Middleware(next), tokenLimit.Middleware(next)
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth/register":
					register.ServeHTTP(w, r)
				case "/oauth/token", "/oauth/revoke":
					token.ServeHTTP(w, r)
				default:
					next.ServeHTTP(w, r)
				}
			})
		})
		a.mcpAuth.Routes(r)
	})
	r.Group(func(r chi.Router) {
		r.Use(middleware.MaxBody(1<<20), middleware.RequireJSON)

		r.Handle("/mcp", a.mcpAuth.Challenge(a.mcp))

		r.Route("/api", func(r chi.Router) {
			// First-run setup: public; the manifest needs the setup token and
			// the callback the state cookie.
			r.Get("/setup", a.setup.HandleStatus)
			r.With(setupLimit.Middleware).Post("/setup/github/manifest", a.setup.HandleManifest)
			r.Get("/setup/github/callback", a.setup.HandleCallback)
			r.Route("/auth", func(r chi.Router) {
				r.Get("/methods", users.HandleMethods(a.cfg.OAuthEnabled(), a.cfg.DevLoginEnabled()))
				signIn := r.With(signInLimit.Middleware)
				if a.oauth != nil {
					signIn.Get("/github", a.oauth.HandleRedirect)
					signIn.Get("/github/callback", a.oauth.HandleCallback)
					// Called by the Next server, not the browser, so no client IP to
					// limit; the token is single-use and bound to the browser's nonce.
					r.Post("/exchange", a.oauth.HandleExchange)
				}
				if a.cfg.DevLoginEnabled() {
					signIn.Post("/dev-login", a.users.HandleDevLogin(a.sessions))
				}
				r.With(a.sessions.RequireCSRF).Post("/refresh", a.sessions.HandleRefresh)
				r.With(a.sessions.RequireCSRF).Post("/logout", a.sessions.HandleLogout)
			})
			r.Group(func(r chi.Router) {
				r.Use(a.sessions.RequireAuth, a.sessions.RequireCSRF, a.ws.Middleware)
				r.Get("/me", a.users.HandleMe)
				r.Get("/setup/checks", a.setup.HandleChecks)
				a.wsAPI.Routes(r)
				r.Route("/projects", func(r chi.Router) {
					a.projects.Routes(r)
					a.tasks.ProjectRoutes(r)
				})
				a.tasks.Routes(r)
				r.Route("/agent", a.agent.Routes)
				r.Route("/settings/anthropic-key", func(r chi.Router) {
					r.Get("/", a.users.HandleGetAnthropicKey)
					r.Post("/", a.users.HandleSetAnthropicKey)
					r.Delete("/", a.users.HandleDeleteAnthropicKey)
				})
				r.Route("/oauth", a.mcpAuth.UserRoutes)
				r.Route("/mcp-tokens", func(r chi.Router) {
					r.Get("/", a.users.HandleListMCPTokens(activeWorkspace))
					r.Post("/", a.users.HandleCreateMCPToken(activeWorkspace))
					r.Delete("/{id}", a.users.HandleRevokeMCPToken)
				})
			})
		})
	})
	return r
}

func activeWorkspace(ctx context.Context) string { return workspaces.FromContext(ctx).ID }
