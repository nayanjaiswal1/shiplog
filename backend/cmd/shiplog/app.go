package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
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
	"github.com/nayanjaiswal1/shiplog/backend/internal/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/mcpauth"
	"github.com/nayanjaiswal1/shiplog/backend/internal/mcptools"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/qa"
	"github.com/nayanjaiswal1/shiplog/backend/internal/report"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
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
	stop     context.CancelFunc // ends background work
	bg       sync.WaitGroup
}

func newApp(ctx context.Context) (*app, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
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
	if err := tester.FailInterrupted(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	reports := report.New(pool)
	mcpAuth := mcpauth.New(pool, cfg.PublicURL)
	a := &app{
		cfg: cfg, pool: pool, sessions: sessions, users: us, ws: ws, syncer: syncer, queue: queue, qa: tester, mcpAuth: mcpAuth,
		projects: &api.Handler{Projects: store, Workspaces: ws, Sync: syncer, Reports: reports, Users: us, QA: tester},
		wsAPI:    &workspaces.Handler{S: ws},
		mcp: &mcp.Server{
			Name: "shiplog", Version: version, Instructions: mcptools.Instructions,
			Tools: mcptools.Tools(store, reports, ws), Prompts: mcptools.Prompts(),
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

// newAgent builds the browser agent on the configured AI provider. Without
// credentials live sessions are off, but saved tests still replay.
func newAgent(cfg *config.Config, pool *pgxpool.Pool, us *users.Service) *agent.Handler {
	m := agent.Model{Limits: agent.Limits{MaxTurns: 60, RunTime: 15 * time.Minute, MaxTokens: int64(cfg.AgentMaxTokens)}}
	if cfg.AgentEnabled() {
		switch cfg.AgentProvider {
		case "anthropic":
			opts := []option.RequestOption{option.WithAPIKey(cfg.AgentAPIKey)}
			if cfg.AgentBaseURL != "" {
				opts = append(opts, option.WithBaseURL(cfg.AgentBaseURL))
			}
			m.Provider = &agent.AnthropicProvider{
				Client: anthropic.NewClient(opts...), Model: cfg.AgentModel, Effort: anthropic.OutputConfigEffort(cfg.AgentEffort),
			}
		case "openai":
			m.Provider = &agent.OpenAIProvider{BaseURL: cfg.AgentBaseURL, APIKey: cfg.AgentAPIKey, Model: cfg.AgentModel}
		}
	}
	var deny []string
	if u, err := url.Parse(cfg.PublicURL); err == nil {
		deny = append(deny, u.Host, u.Hostname())
	}
	return &agent.Handler{
		M: agent.NewManager(agent.Config{
			ChromePath: cfg.ChromePath, AllowHosts: cfg.AgentAllowHosts, DenyHosts: deny,
			Slots: cfg.AgentSlots, PerUser: cfg.AgentPerUser, Idle: 10 * time.Minute, Glide: 450 * time.Millisecond, Model: m,
			// No server key: each user's own Anthropic key (Settings → AI testing).
			UserProvider: func(ctx context.Context, userID string) (agent.Provider, error) {
				key, err := us.AnthropicKey(ctx, userID)
				if errors.Is(err, users.ErrNoAnthropicKey) {
					return nil, nil
				}
				if err != nil {
					return nil, err
				}
				return &agent.AnthropicProvider{Client: anthropic.NewClient(option.WithAPIKey(key)), Model: cfg.AgentModel, Effort: anthropic.OutputConfigEffort(cfg.AgentEffort)}, nil
			},
		}),
		Store: agent.NewStore(pool),
	}
}

// start runs the agent's idle reaper and, if enabled, its replay worker,
// the sync job workers and the reconcile loop.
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

func (a *app) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(chimw.Recoverer, middleware.SecureHeaders)
	if a.webhook != nil {
		// Outside the 1 MiB JSON-API limit: GitHub payloads reach 25 MiB.
		r.With(middleware.MaxBody(ghsync.MaxWebhookBody)).Post("/api/github/webhook", a.webhook.ServeHTTP)
	}
	// OAuth for remote MCP clients: token requests are form-encoded, so outside RequireJSON.
	a.mcpAuth.Routes(r)
	r.Group(func(r chi.Router) {
		r.Use(middleware.MaxBody(1<<20), middleware.RequireJSON)

		r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
			if err := a.pool.Ping(r.Context()); err != nil {
				httputil.WriteError(w, http.StatusServiceUnavailable, "database unavailable")
				return
			}
			httputil.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version})
		})
		r.Handle("/mcp", a.mcpAuth.Challenge(a.mcp))

		r.Route("/api", func(r chi.Router) {
			r.Route("/auth", func(r chi.Router) {
				r.Get("/methods", users.HandleMethods(a.cfg.OAuthEnabled(), a.cfg.DevLoginEnabled()))
				if a.oauth != nil {
					r.Get("/github", a.oauth.HandleRedirect)
					r.Get("/github/callback", a.oauth.HandleCallback)
					r.Post("/exchange", a.oauth.HandleExchange)
				}
				if a.cfg.DevLoginEnabled() {
					r.Post("/dev-login", a.users.HandleDevLogin(a.sessions))
				}
				r.With(a.sessions.RequireCSRF).Post("/refresh", a.sessions.HandleRefresh)
				r.With(a.sessions.RequireCSRF).Post("/logout", a.sessions.HandleLogout)
			})
			r.Group(func(r chi.Router) {
				r.Use(a.sessions.RequireAuth, a.sessions.RequireCSRF, a.ws.Middleware)
				r.Get("/me", a.users.HandleMe)
				a.wsAPI.Routes(r)
				r.Route("/projects", a.projects.Routes)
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
