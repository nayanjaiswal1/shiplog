package ghsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
)

// Resource is what a targeted repo sync refreshes.
type Resource string

// Resources a webhook can name.
const (
	Pulls  Resource = "pulls"
	Tags   Resource = "tags" // and the CI runs at new tags
	Issues Resource = "issues"
	Runs   Resource = "runs"
	All    Resource = "all"
)

const (
	// KindRepo is the job that refreshes one resource of one GitHub repo in
	// every project, of the workspaces linked to an installation, holding it.
	KindRepo     = "ghsync.repo"
	repoAttempts = 5
	// waitForRun is how long a repo job waits while a whole-project sync of
	// the same project runs; that sync may already be past the resource.
	waitForRun     = 30 * time.Second
	reconcileBatch = 100
	keepDeliveries = 30 * 24 * time.Hour
)

type repoJob struct {
	Installation int64    `json:"installation_id"`
	Repo         string   `json:"repo"`
	Resource     Resource `json:"resource"`
}

// EnqueueRepo queues a refresh of res for repo (owner/name) as seen by the
// App installation. A refresh of the same repo and resource already waiting
// absorbs it.
func EnqueueRepo(ctx context.Context, tx pgx.Tx, installation int64, repo string, res Resource) error {
	repo = strings.ToLower(repo)
	return jobs.Enqueue(ctx, tx, KindRepo, fmt.Sprintf("%d/%s/%s", installation, repo, res),
		repoJob{Installation: installation, Repo: repo, Resource: res}, repoAttempts)
}

// KindPRPreview is the job that brings a PR's preview, or the task that
// opened the PR, in line with GitHub (package tasks handles it; contracts
// m5 §3.3). Its key is "<repo>#<number>", so events of one PR coalesce.
const (
	KindPRPreview     = "pr-preview-sync"
	prPreviewAttempts = 5
)

// PRPreviewJob is the payload of KindPRPreview.
type PRPreviewJob struct {
	Installation int64  `json:"installation_id"`
	Repo         string `json:"repo"` // owner/name, lower case
	Number       int    `json:"number"`
}

// EnqueuePRPreview queues a sync of one PR's preview, as seen by the App
// installation; one already waiting covers it.
func EnqueuePRPreview(ctx context.Context, q jobs.Execer, installation int64, repo string, number int) error {
	repo = strings.ToLower(repo)
	return jobs.Enqueue(ctx, q, KindPRPreview, fmt.Sprintf("%s#%d", repo, number),
		PRPreviewJob{Installation: installation, Repo: repo, Number: number}, prPreviewAttempts)
}

func (s *Syncer) repoJob(ctx context.Context, j jobs.Job) error {
	var in repoJob
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return jobs.Permanent(fmt.Errorf("decode payload: %w", err))
	}
	// Only workspaces linked to the installation that sent the event: other
	// workspaces holding the same repo read GitHub with their own credentials.
	rows, err := s.pool.Query(ctx,
		`SELECT r.project_id::text, r.id::text FROM repos r
		 JOIN projects p ON p.id = r.project_id JOIN workspaces w ON w.id = p.workspace_id
		 WHERE w.github_installation_id = $1 AND w.github_suspended_at IS NULL AND lower(r.full_name) = $2`,
		in.Installation, in.Repo)
	if err != nil {
		return fmt.Errorf("ghsync: find repo %s: %w", in.Repo, err)
	}
	type target struct{ project, repo string }
	targets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (target, error) {
		var t target
		return t, r.Scan(&t.project, &t.repo)
	})
	if err != nil {
		return fmt.Errorf("ghsync: find repo %s: %w", in.Repo, err)
	}
	if len(targets) == 0 {
		return nil
	}
	ids := make([]string, len(targets))
	for i, t := range targets {
		ids[i] = t.project
	}
	var running bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM sync_runs WHERE project_id = ANY($1::uuid[]) AND status = 'running')`, ids,
	).Scan(&running); err != nil {
		return fmt.Errorf("ghsync: running syncs: %w", err)
	}
	if running {
		return jobs.RetryAfter(waitForRun)
	}
	var errs []error
	transient := false
	for _, t := range targets {
		p, err := s.projects.ByID(ctx, t.project)
		if errors.Is(err, projects.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		for _, r := range p.Repos {
			if r.ID != t.repo {
				continue
			}
			if err := s.SyncRepo(ctx, p, r, in.Resource); err != nil {
				errs = append(errs, err)
				transient = transient || !permanent(err)
			}
		}
	}
	err = errors.Join(errs...)
	if err != nil && !transient {
		return jobs.Permanent(err)
	}
	return err
}

// Syncing reports whether a sync that may still change repo (owner/name) of
// project projectID is queued or running: a whole-project sync, or a
// webhook refresh of the repo.
func (s *Syncer) Syncing(ctx context.Context, projectID, repo string) (bool, error) {
	var busy bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM sync_runs WHERE project_id = $1 AND status = 'running')
		     OR EXISTS (SELECT 1 FROM jobs WHERE kind = $2 AND status IN ('queued', 'running')
		                AND split_part(key, '/', 2) || '/' || split_part(key, '/', 3) = lower($3))`,
		projectID, KindRepo, repo).Scan(&busy)
	if err != nil {
		return false, fmt.Errorf("ghsync: syncing %s: %w", repo, err)
	}
	return busy, nil
}

// SyncRepo refreshes one resource of repo r of project p with the
// workspace's App installation, re-derives the repo's links when PRs or tags
// changed, and records the outcome on the repo for the UI.
func (s *Syncer) SyncRepo(ctx context.Context, p projects.Project, r projects.Repo, res Resource) error {
	err := s.syncResource(ctx, p, r, res)
	if ctx.Err() != nil {
		return err // stopped by shutdown: not the repo's state
	}
	msg := ""
	if err != nil {
		msg = userMessage(err)
	}
	if _, uerr := s.pool.Exec(ctx,
		`UPDATE repos SET live_error = $2, live_synced_at = CASE WHEN $2 = '' THEN now() ELSE live_synced_at END WHERE id = $1`,
		r.ID, msg); uerr != nil {
		return errors.Join(err, fmt.Errorf("ghsync: record live state: %w", uerr))
	}
	return err
}

func (s *Syncer) syncResource(ctx context.Context, p projects.Project, r projects.Repo, res Resource) error {
	gh, err := s.ws.GitHub(ctx, p.WorkspaceID, "")
	if err != nil {
		return err
	}
	var st Stats
	base := "/repos/" + r.FullName
	relink := true
	switch res {
	case Pulls:
		err = s.syncPulls(ctx, gh, r.ID, base, &st)
	case Tags:
		if err = s.syncTags(ctx, gh, r.ID, base, &st); err == nil {
			err = s.syncRuns(ctx, gh, r.ID, base, &st)
		}
	case Issues:
		err, relink = s.syncIssues(ctx, gh, r.ID, base, &st), false
	case Runs:
		err, relink = s.syncRuns(ctx, gh, r.ID, base, &st), false
	case All:
		err = s.syncRepo(ctx, gh, r, &st)
	default:
		return fmt.Errorf("ghsync: unknown resource %q", res)
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w", r.FullName, res, err)
	}
	if relink {
		if _, err := s.relinkRepo(ctx, core.NewRules(p.Settings), r); err != nil {
			return fmt.Errorf("relink %s: %w", r.FullName, err)
		}
	}
	return nil
}

// Maintain runs Reconcile and prunes old webhook deliveries every 10
// minutes until ctx ends. Every replica may run it: both are idempotent.
func (s *Syncer) Maintain(ctx context.Context, every time.Duration) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		if err := s.Reconcile(ctx, every); err != nil && ctx.Err() == nil {
			slog.Error("ghsync: reconcile", "error", err)
		}
		if _, err := s.pool.Exec(ctx, `DELETE FROM github_deliveries WHERE received_at < now() - $1::interval`,
			fmt.Sprintf("%d seconds", int(keepDeliveries.Seconds()))); err != nil && ctx.Err() == nil {
			slog.Error("ghsync: prune deliveries", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Reconcile is the safety net for missed webhooks. It queues a whole sync of
// up to reconcileBatch projects in App-linked workspaces that started none
// within every, and fails runs whose job is gone (dead after its worker died
// on the last attempt, or started by a server before the queue existed).
func (s *Syncer) Reconcile(ctx context.Context, every time.Duration) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`INSERT INTO sync_runs (project_id, status)
			 SELECT p.id, 'running' FROM projects p JOIN workspaces w ON w.id = p.workspace_id
			 WHERE w.github_installation_id IS NOT NULL AND w.github_suspended_at IS NULL
			   AND EXISTS (SELECT 1 FROM repos r WHERE r.project_id = p.id)
			   AND NOT EXISTS (SELECT 1 FROM sync_runs s WHERE s.project_id = p.id
			                   AND (s.status = 'running' OR s.started_at > now() - $1::interval))
			 ORDER BY p.id LIMIT $2
			 ON CONFLICT (project_id) WHERE status = 'running' DO NOTHING
			 RETURNING id`,
			fmt.Sprintf("%d seconds", int(every.Seconds())), reconcileBatch)
		if err != nil {
			return fmt.Errorf("queue stale projects: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("queue stale projects: %w", err)
		}
		for _, id := range ids {
			if err := enqueueRun(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("ghsync: reconcile: %w", err)
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE sync_runs s SET status = 'failed', error = 'The sync stopped unexpectedly. Run it again.', finished_at = now()
		 WHERE s.status = 'running' AND NOT EXISTS (
		   SELECT 1 FROM jobs j WHERE j.kind = $1 AND j.key = s.id::text AND j.status IN ('queued', 'running'))`,
		KindProject); err != nil {
		return fmt.Errorf("ghsync: fail orphaned runs: %w", err)
	}
	return nil
}
