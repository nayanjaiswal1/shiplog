package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"
	ghoauth "golang.org/x/oauth2/github"

	"github.com/nayanjaiswal1/shiplog/backend/internal/api"
	"github.com/nayanjaiswal1/shiplog/backend/internal/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/mcptools"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/qa"
	"github.com/nayanjaiswal1/shiplog/backend/internal/report"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/auth"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/db"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/mcp"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/middleware"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/oauth"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/secrets"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

type app struct {
	cfg      *config.Config
	pool     *pgxpool.Pool
	sessions *auth.Sessions
	oauth    *oauth.Flow
	users    *users.Service
	projects *api.Handler
	syncer   *ghsync.Syncer
	qa       *qa.Service
	mcp      *mcp.Server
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
	syncer := ghsync.New(pool, us)
	if err := syncer.FailInterrupted(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	tester := qa.New(pool, us, vault, cfg.BrowserURL)
	if err := tester.FailInterrupted(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	store := projects.NewStore(pool)
	reports := report.New(pool)
	a := &app{
		cfg: cfg, pool: pool, sessions: sessions, users: us, syncer: syncer, qa: tester,
		projects: &api.Handler{Projects: store, Sync: syncer, Reports: reports, Users: us, QA: tester},
		mcp: &mcp.Server{
			Name: "shiplog", Version: version, Instructions: mcptools.Instructions,
			Tools: mcptools.Tools(store, reports), Prompts: mcptools.Prompts(),
			Authenticate: us.AuthenticateMCP,
		},
	}
	if cfg.OAuthEnabled() {
		a.oauth = oauth.New(oauth.Config{
			Provider: "github",
			OAuth2: &oauth2.Config{
				ClientID: cfg.GitHubClientID, ClientSecret: cfg.GitHubClientSecret, Endpoint: ghoauth.Endpoint,
				// repo: read private repos' PRs, tags, issues and runs. GitHub has no read-only repo scope.
				Scopes:      []string{"repo", "read:user"},
				RedirectURL: cfg.PublicURL + "/api/auth/github/callback",
			},
			FrontendURL: cfg.PublicURL, SecureCookies: cfg.SecureCookies(), ExchangeTable: "oauth_exchanges",
		}, pool, sessions, func(ctx context.Context, t *oauth2.Token) (string, error) {
			return us.UpsertFromToken(ctx, t.AccessToken)
		})
	}
	return a, nil
}

func (a *app) close() {
	a.syncer.Shutdown()
	a.qa.Shutdown()
	a.pool.Close()
}

func (a *app) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(chimw.Recoverer, middleware.SecureHeaders, middleware.MaxBody(1<<20), middleware.RequireJSON)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.pool.Ping(r.Context()); err != nil {
			httputil.WriteError(w, http.StatusServiceUnavailable, "database unavailable")
			return
		}
		httputil.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version})
	})
	r.Handle("/mcp", a.mcp)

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
			r.Use(a.sessions.RequireAuth, a.sessions.RequireCSRF)
			r.Get("/me", a.users.HandleMe)
			r.Route("/projects", a.projects.Routes)
			r.Route("/settings/anthropic-key", func(r chi.Router) {
				r.Get("/", a.users.HandleGetAnthropicKey)
				r.Post("/", a.users.HandleSetAnthropicKey)
				r.Delete("/", a.users.HandleDeleteAnthropicKey)
			})
			r.Route("/mcp-tokens", func(r chi.Router) {
				r.Get("/", a.users.HandleListMCPTokens)
				r.Post("/", a.users.HandleCreateMCPToken)
				r.Delete("/{id}", a.users.HandleRevokeMCPToken)
			})
		})
	})
	return r
}
