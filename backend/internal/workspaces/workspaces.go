// Package workspaces is shiplog's tenant: members with roles, invites, the
// linked GitHub App installation, and GitHub read access mirrored per user so
// a member sees only the projects whose repos they can read on GitHub.
package workspaces

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
)

// Roles, strongest first.
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// Service reads and writes workspaces.
type Service struct {
	pool  *pgxpool.Pool
	users *users.Service
	// app is nil when no GitHub App is configured: workspaces then sync with
	// the signed-in user's token, as before.
	app *github.App
}

// New returns a Service; app may be nil.
func New(pool *pgxpool.Pool, us *users.Service, app *github.App) *Service {
	return &Service{pool: pool, users: us, app: app}
}

// Current is the caller's active workspace and their role in it.
type Current struct {
	ID       string
	Name     string
	Role     string
	Personal bool
}

// CanManage reports whether the role may change projects, repos and members.
func (c Current) CanManage() bool { return c.Role == RoleOwner || c.Role == RoleAdmin }

// Resolve returns the user's active workspace, falling back to their personal
// one when none is set or they were removed from it. ErrNoUser when the user
// does not exist.
func (s *Service) Resolve(ctx context.Context, userID string) (Current, error) {
	var c Current
	err := s.pool.QueryRow(ctx,
		`SELECT w.id::text, w.name, m.role, w.personal_owner IS NOT NULL
		 FROM users u
		 JOIN workspace_members m ON m.user_id = u.id
		 JOIN workspaces w ON w.id = m.workspace_id
		 WHERE u.id = $1
		 ORDER BY COALESCE(w.id = u.active_workspace_id, false) DESC, COALESCE(w.personal_owner = u.id, false) DESC, m.created_at
		 LIMIT 1`, userID,
	).Scan(&c.ID, &c.Name, &c.Role, &c.Personal)
	if errors.Is(err, pgx.ErrNoRows) {
		return Current{}, ErrNoUser
	}
	if err != nil {
		return Current{}, fmt.Errorf("workspaces: resolve: %w", err)
	}
	return c, nil
}

type ctxKey struct{}

// Middleware puts the caller's Current workspace in the request context.
// Mount it after auth.RequireAuth.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, _ := auth.UserID(r.Context())
		c, err := s.Resolve(r.Context(), uid)
		if errors.Is(err, ErrNoUser) {
			httputil.WriteError(w, http.StatusUnauthorized, "Authentication required.")
			return
		}
		if err != nil {
			slog.Error("workspaces: middleware", "error", err)
			httputil.WriteError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, c)))
	})
}

// FromContext returns the workspace set by Middleware.
func FromContext(ctx context.Context) Current {
	c, _ := ctx.Value(ctxKey{}).(Current)
	return c
}

// GitHub returns the client a workspace reads GitHub with: its App
// installation's token when linked and not suspended, else userID's token.
// Background work passes userID "" and fails with ErrNoInstallation when the
// workspace has no usable installation.
func (s *Service) GitHub(ctx context.Context, workspaceID, userID string) (*github.Client, error) {
	if s.app != nil {
		inst, err := s.installation(ctx, workspaceID)
		if err != nil {
			return nil, err
		}
		if inst != 0 {
			return s.app.Client(ctx, inst)
		}
	}
	if userID == "" {
		return nil, ErrNoInstallation
	}
	return s.users.GitHub(ctx, userID)
}

// Installation returns the usable App installation id of a workspace (not
// suspended), 0 when it has none. The git provider factory uses it.
func (s *Service) Installation(ctx context.Context, workspaceID string) (int64, error) {
	return s.installation(ctx, workspaceID)
}

// installation returns the usable installation id of a workspace, 0 if none.
func (s *Service) installation(ctx context.Context, workspaceID string) (int64, error) {
	var inst *int64
	err := s.pool.QueryRow(ctx,
		`SELECT github_installation_id FROM workspaces WHERE id = $1 AND github_suspended_at IS NULL`, workspaceID,
	).Scan(&inst)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && inst == nil) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("workspaces: installation: %w", err)
	}
	return *inst, nil
}

// accessTTL is how long a mirrored repo permission is trusted before it is
// checked with GitHub again.
//
// ponytail: polled per user on read, at most accessBatch repos per request;
// `member` and `repository` webhooks make a repo's rows stale at once
// (InvalidateAccess). Org membership changes still wait for the TTL.
const (
	accessTTL   = 15 * time.Minute
	accessBatch = 100
	accessLimit = 8 // concurrent GitHub checks
)

// RefreshAccess re-checks, with the user's own GitHub token, the repos of the
// workspace whose mirrored permission for this user is missing or stale.
// GitHub being unreachable keeps the last known answer; a repo never checked
// stays hidden.
func (s *Service) RefreshAccess(ctx context.Context, workspaceID, userID string) {
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT lower(r.full_name) FROM repos r
		 JOIN projects p ON p.id = r.project_id
		 LEFT JOIN repo_access a ON a.user_id = $2 AND a.full_name = lower(r.full_name)
		 WHERE p.workspace_id = $1 AND (a.checked_at IS NULL OR a.checked_at < now() - $3::interval)
		 LIMIT $4`, workspaceID, userID, accessTTL.String(), accessBatch)
	if err != nil {
		slog.Error("workspaces: stale repos", "error", err)
		return
	}
	stale, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		slog.Error("workspaces: scan stale repos", "error", err)
		return
	}
	if len(stale) == 0 {
		return
	}
	gh, err := s.users.GitHub(ctx, userID)
	if err != nil {
		slog.Error("workspaces: user github client", "error", err)
		return
	}
	readable, checked := s.check(ctx, gh, stale)
	if err := s.record(ctx, userID, checked, readable); err != nil {
		slog.Error("workspaces: record access", "error", err)
	}
}

// check asks GitHub whether gh can read each repo. It returns the answers for
// the repos it could check, and those repos.
func (s *Service) check(ctx context.Context, gh *github.Client, repos []string) (readable []bool, checked []string) {
	type answer struct {
		ok, known bool
	}
	answers := make([]answer, len(repos))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(accessLimit)
	for i, full := range repos {
		g.Go(func() error {
			owner, name, _ := strings.Cut(full, "/")
			_, err := gh.Repository(gctx, owner, name)
			switch {
			case err == nil:
				answers[i] = answer{ok: true, known: true}
			case errors.Is(err, github.ErrNotFound), errors.Is(err, github.ErrForbidden):
				answers[i] = answer{known: true}
			default:
				slog.Warn("workspaces: check repo access", "repo", full, "error", err)
			}
			return nil
		})
	}
	_ = g.Wait() // the goroutines never return an error
	for i, a := range answers {
		if a.known {
			checked = append(checked, repos[i])
			readable = append(readable, a.ok)
		}
	}
	return readable, checked
}

func (s *Service) record(ctx context.Context, userID string, repos []string, readable []bool) error {
	if len(repos) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO repo_access (user_id, full_name, readable)
		 SELECT $1, lower(r), ok FROM unnest($2::text[], $3::bool[]) AS t(r, ok)
		 ON CONFLICT (user_id, full_name) DO UPDATE SET readable = EXCLUDED.readable, checked_at = now()`,
		userID, repos, readable)
	if err != nil {
		return fmt.Errorf("workspaces: record access: %w", err)
	}
	return nil
}

// CheckRepos confirms, before repos are attached to a project in workspace
// ws, that the user can read each one on GitHub and, when the workspace is
// linked to the App, that the installation covers it. It returns problems
// keyed by repo name and records the user's access.
func (s *Service) CheckRepos(ctx context.Context, ws Current, userID string, repos []string) (map[string]string, error) {
	gh, err := s.users.GitHub(ctx, userID)
	if err != nil {
		return nil, err
	}
	var inst *github.Client
	if s.app != nil {
		id, err := s.installation(ctx, ws.ID)
		if err != nil {
			return nil, err
		}
		if id != 0 {
			if inst, err = s.app.Client(ctx, id); err != nil {
				return nil, err
			}
		}
	}
	problems := map[string]string{}
	var readable []bool
	var checked []string
	for _, full := range repos {
		owner, name, _ := strings.Cut(full, "/")
		_, err := gh.Repository(ctx, owner, name)
		switch {
		case errors.Is(err, github.ErrNotFound), errors.Is(err, github.ErrForbidden):
			problems[full] = "not found, or your GitHub account cannot read it"
			checked, readable = append(checked, full), append(readable, false)
			continue
		case errors.Is(err, github.ErrUnauthorized):
			problems[full] = "GitHub rejected your token; sign in again"
			continue
		case err != nil:
			return nil, fmt.Errorf("check %s: %w", full, err)
		}
		checked, readable = append(checked, full), append(readable, true)
		if inst == nil {
			continue
		}
		if _, err := inst.Repository(ctx, owner, name); errors.Is(err, github.ErrNotFound) || errors.Is(err, github.ErrForbidden) {
			problems[full] = "the shiplog GitHub App is not installed on it; add it to the installation"
		} else if err != nil {
			return nil, fmt.Errorf("check %s with installation: %w", full, err)
		}
	}
	if err := s.record(ctx, userID, checked, readable); err != nil {
		return nil, err
	}
	return problems, nil
}
