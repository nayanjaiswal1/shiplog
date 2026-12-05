// Package ghsync copies a project's GitHub facts (merged PRs with files,
// version tags with their commit ranges, issues, CI runs at tags) into
// Postgres, incrementally, then re-derives classifications and links.
package ghsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// ErrRunning means the project already has a sync in progress.
var ErrRunning = errors.New("ghsync: a sync is already running")

// runTimeout bounds one sync, rate-limit waits included.
const runTimeout = 2 * time.Hour

// Syncer runs syncs in the background of this process.
//
// ponytail: in-process goroutines; a restart fails the running sync (see
// FailInterrupted) and the user re-runs it. A queue + workers (#27) replace
// this when syncs must survive restarts or run on several replicas.
type Syncer struct {
	pool   *pgxpool.Pool
	ws     *workspaces.Service
	base   context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New returns a Syncer. Call Shutdown to stop running syncs.
func New(pool *pgxpool.Pool, ws *workspaces.Service) *Syncer {
	ctx, cancel := context.WithCancel(context.Background())
	return &Syncer{pool: pool, ws: ws, base: ctx, cancel: cancel}
}

// FailInterrupted marks syncs left "running" by a previous process as failed.
func (s *Syncer) FailInterrupted(ctx context.Context) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE sync_runs SET status = 'failed', error = 'Interrupted by a server restart. Run the sync again.', finished_at = now()
		 WHERE status = 'running'`)
	if err != nil {
		return fmt.Errorf("ghsync: fail interrupted: %w", err)
	}
	return nil
}

// Shutdown cancels running syncs and waits for them to record their state.
func (s *Syncer) Shutdown() {
	s.cancel()
	s.wg.Wait()
}

// Start begins a sync of p started by userID. It reads GitHub as the
// workspace's App installation when linked, else with userID's token.
func (s *Syncer) Start(ctx context.Context, p projects.Project, userID string) (int64, error) {
	var runID int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO sync_runs (project_id, started_by, status) VALUES ($1, $2, 'running') RETURNING id`,
		p.ID, userID).Scan(&runID)
	if db.IsUniqueViolation(err) {
		return 0, ErrRunning
	}
	if err != nil {
		return 0, fmt.Errorf("ghsync: start: %w", err)
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.base, runTimeout)
		defer cancel()
		stats, err := s.run(ctx, p, userID)
		s.finish(runID, stats, err)
	}()
	return runID, nil
}

// Run syncs p synchronously (used by tests and the CLI).
func (s *Syncer) Run(ctx context.Context, p projects.Project, userID string) (Stats, error) {
	return s.run(ctx, p, userID)
}

// Stats counts what one sync fetched.
type Stats struct {
	PRs    int `json:"prs"`
	Tags   int `json:"tags"`
	Issues int `json:"issues"`
	Runs   int `json:"runs"`
	Linked int `json:"linked"`
}

func (s *Syncer) run(ctx context.Context, p projects.Project, userID string) (Stats, error) {
	var st Stats
	gh, err := s.ws.GitHub(ctx, p.WorkspaceID, userID)
	if err != nil {
		return st, err
	}
	for _, r := range p.Repos {
		if err := s.syncRepo(ctx, gh, r, &st); err != nil {
			return st, fmt.Errorf("%s: %w", r.FullName, err)
		}
	}
	n, err := s.Relink(ctx, p)
	st.Linked = n
	return st, err
}

func (s *Syncer) finish(runID int64, st Stats, runErr error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	status, msg := "succeeded", ""
	if runErr != nil {
		status, msg = "failed", userMessage(runErr)
		slog.Error("ghsync: run failed", "run", runID, "error", runErr)
	}
	stats, _ := json.Marshal(st)
	if _, err := s.pool.Exec(ctx,
		`UPDATE sync_runs SET status = $2, error = $3, stats = $4, finished_at = now() WHERE id = $1`,
		runID, status, msg, stats); err != nil {
		slog.Error("ghsync: record finish", "run", runID, "error", err)
	}
}

// userMessage turns a sync error into text safe to show in the UI.
func userMessage(err error) string {
	switch {
	case errors.Is(err, github.ErrUnauthorized):
		return "GitHub rejected your token. Sign in again."
	case errors.Is(err, github.ErrForbidden):
		return "GitHub denied access to a repo; check the GitHub App's permissions: " + err.Error()
	case errors.Is(err, github.ErrNotFound):
		return "A repo was not found, or your GitHub account cannot read it: " + err.Error()
	case errors.Is(err, context.Canceled):
		return "The sync was stopped by a server shutdown. Run it again."
	case errors.Is(err, context.DeadlineExceeded):
		return "The sync took too long and was stopped. Run it again; it continues where it left off."
	}
	return "Sync failed: " + err.Error()
}
