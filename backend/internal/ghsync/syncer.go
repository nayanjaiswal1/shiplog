// Package ghsync copies a project's GitHub facts (merged PRs with files,
// version tags with their commit ranges, issues, CI runs at tags) into
// Postgres, incrementally, then re-derives classifications and links. Syncs
// run as queued jobs: whole projects (by hand, or the reconcile loop) and
// single repos (GitHub App webhooks).
package ghsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// ErrRunning means the project already has a sync in progress.
var ErrRunning = errors.New("ghsync: a sync is already running")

const (
	// KindProject is the job that runs one sync_runs row: a whole project.
	KindProject = "ghsync.project"
	// runTimeout bounds one project sync, rate-limit waits included.
	runTimeout = 2 * time.Hour
	// projectAttempts: transient failures (rate limits, GitHub 5xx) retry
	// with backoff; the run stays "running" meanwhile.
	projectAttempts = 3
)

// Syncer copies GitHub facts into Postgres. Syncs run as jobs (package
// jobs) on the workers of any shiplog process, so they survive restarts.
type Syncer struct {
	pool     *pgxpool.Pool
	ws       *workspaces.Service
	projects *projects.Store
}

// New returns a Syncer. Register its job handlers with Register.
func New(pool *pgxpool.Pool, ws *workspaces.Service, store *projects.Store) *Syncer {
	return &Syncer{pool: pool, ws: ws, projects: store}
}

// Register adds the Syncer's job handlers to q.
func (s *Syncer) Register(q *jobs.Queue) {
	q.Handle(KindProject, s.projectJob)
	q.Handle(KindRepo, s.repoJob)
}

// Start queues a sync of p started by userID. It reads GitHub as the
// workspace's App installation when linked, else with userID's token.
func (s *Syncer) Start(ctx context.Context, p projects.Project, userID string) (int64, error) {
	var runID int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO sync_runs (project_id, started_by, status) VALUES ($1, $2, 'running') RETURNING id`,
			p.ID, userID).Scan(&runID); err != nil {
			return err
		}
		return enqueueRun(ctx, tx, runID)
	})
	if db.IsUniqueViolation(err) {
		return 0, ErrRunning
	}
	if err != nil {
		return 0, fmt.Errorf("ghsync: start: %w", err)
	}
	return runID, nil
}

func enqueueRun(ctx context.Context, tx pgx.Tx, runID int64) error {
	return jobs.Enqueue(ctx, tx, KindProject, strconv.FormatInt(runID, 10), runJob{RunID: runID}, projectAttempts)
}

type runJob struct {
	RunID int64 `json:"run_id"`
}

// projectJob runs a queued sync_runs row. A run already finished is skipped,
// so a job claimed twice is harmless.
func (s *Syncer) projectJob(ctx context.Context, j jobs.Job) error {
	var in runJob
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return jobs.Permanent(fmt.Errorf("decode payload: %w", err))
	}
	var projectID, status string
	var userID *string
	err := s.pool.QueryRow(ctx,
		`SELECT project_id::text, started_by::text, status FROM sync_runs WHERE id = $1`, in.RunID,
	).Scan(&projectID, &userID, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // the project was deleted with its runs
	}
	if err != nil {
		return fmt.Errorf("ghsync: load run %d: %w", in.RunID, err)
	}
	if status != "running" {
		return nil // already finished, or failed by Reconcile
	}
	p, err := s.projects.ByID(ctx, projectID)
	if errors.Is(err, projects.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	uid := ""
	if userID != nil {
		uid = *userID
	}
	rctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	stats, runErr := s.run(rctx, p, uid)
	if runErr != nil && ctx.Err() != nil {
		return runErr // shutdown: the job goes back to the queue, the run stays "running"
	}
	if runErr != nil && !permanent(runErr) && !j.Final() {
		return runErr
	}
	s.finish(in.RunID, stats, runErr)
	if runErr != nil {
		return jobs.Permanent(runErr)
	}
	return nil
}

// Run syncs p synchronously (used by tests).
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

// permanent reports errors that retrying will not fix.
func permanent(err error) bool {
	return errors.Is(err, github.ErrUnauthorized) || errors.Is(err, github.ErrForbidden) ||
		errors.Is(err, github.ErrNotFound) || errors.Is(err, workspaces.ErrNoInstallation)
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
	case errors.Is(err, workspaces.ErrNoInstallation):
		return "The workspace's GitHub App installation is missing or suspended. Run the sync yourself, or reinstall the App."
	case errors.Is(err, context.Canceled):
		return "The sync was stopped. Run it again."
	case errors.Is(err, context.DeadlineExceeded):
		return "The sync took too long and was stopped. Run it again; it continues where it left off."
	}
	return "Sync failed: " + err.Error()
}
