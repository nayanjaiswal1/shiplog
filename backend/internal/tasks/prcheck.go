package tasks

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
)

// The one-minute check (contracts m5 §3.3): installs without a public
// address get no webhooks, so open PRs are listed and compared with the
// tasks table. Several API replicas may run it: jobs of one key coalesce.

// maxCheckRepos bounds the repos one check lists.
//
// ponytail: an install with more repos under PR previews checks the first
// maxCheckRepos (by installation and name) each pass; page across passes if
// that ever matters, webhooks cover every repo meanwhile.
const maxCheckRepos = 1000

// maxCheckTasks bounds the stored PRs one repo is compared with.
const maxCheckTasks = 2 * gitprovider.MaxOpenPRs

// CheckPRs runs the check every interval until ctx ends. ETags live in
// memory, so a restart lists every repo once in full.
func (s *Service) CheckPRs(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	etags := map[string]string{}
	for {
		var err error
		if etags, err = s.checkPRs(ctx, etags); err != nil && ctx.Err() == nil {
			slog.Error("tasks: pr check", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// checkPRs is one pass. It returns the ETags of the repos it listed (a repo
// no longer checked drops out).
func (s *Service) checkPRs(ctx context.Context, etags map[string]string) (map[string]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT w.github_installation_id, lower(r.full_name), min(w.id::text), bool_or(p.pr_previews)
		 FROM projects p JOIN repos r ON r.project_id = p.id JOIN workspaces w ON w.id = p.workspace_id
		 WHERE w.github_installation_id IS NOT NULL AND w.github_suspended_at IS NULL
		   AND (p.pr_previews OR EXISTS (SELECT 1 FROM tasks t WHERE t.workspace_id = w.id AND t.repo = lower(r.full_name)
		                                 AND t.pr_state = 'open'))
		 GROUP BY 1, 2 ORDER BY 1, 2 LIMIT $1`, maxCheckRepos)
	if err != nil {
		return etags, fmt.Errorf("repos to check: %w", err)
	}
	type repo struct {
		inst     int64
		name, ws string
		previews bool
	}
	repos, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (repo, error) {
		var x repo
		return x, r.Scan(&x.inst, &x.name, &x.ws, &x.previews)
	})
	if err != nil {
		return etags, fmt.Errorf("scan repos to check: %w", err)
	}
	next := make(map[string]string, len(repos))
	for _, r := range repos {
		// The flag is in the key: a 304 says only that the PRs did not
		// change, so turning previews on must list them in full again.
		key := strconv.FormatInt(r.inst, 10) + "/" + r.name + "/" + strconv.FormatBool(r.previews)
		next[key] = etags[key]
		etag, err := s.checkRepo(ctx, r.inst, r.name, r.ws, r.previews, etags[key])
		if err != nil {
			if ctx.Err() != nil {
				return next, nil
			}
			slog.Warn("tasks: pr check of a repo", "repo", r.name, "error", err)
			continue
		}
		next[key] = etag
	}
	return next, nil
}

// storedPR is a PR as the tasks table knows it.
type storedPR struct {
	kind, head string
}

// checkRepo lists the repo's open PRs and queues a sync of each that
// differs from the tasks table, and of each stored open PR not listed.
func (s *Service) checkRepo(ctx context.Context, inst int64, repo, workspaceID string, previews bool, etag string) (string, error) {
	prov, err := s.provider(ctx, workspaceID)
	if err != nil {
		return etag, err
	}
	prs, newETag, notModified, err := prov.ListOpenPRs(ctx, repo, etag)
	if err != nil {
		return etag, fmt.Errorf("list open prs: %w", err)
	}
	if notModified {
		return etag, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT t.pr_number, t.kind, t.pr_head_sha FROM tasks t JOIN workspaces w ON w.id = t.workspace_id
		 WHERE w.github_installation_id = $1 AND t.repo = $2 AND t.pr_number IS NOT NULL AND t.pr_state = 'open'
		   AND (t.kind = 'task' OR t.desired = 'running')
		 ORDER BY t.pr_number DESC LIMIT $3`, inst, repo, maxCheckTasks)
	if err != nil {
		return etag, fmt.Errorf("stored prs: %w", err)
	}
	stored := map[int][]storedPR{}
	var n int
	var x storedPR
	if _, err := pgx.ForEachRow(rows, []any{&n, &x.kind, &x.head}, func() error {
		stored[n] = append(stored[n], x)
		return nil
	}); err != nil {
		return etag, fmt.Errorf("scan stored prs: %w", err)
	}
	var queue []int
	for _, pr := range prs {
		if prChanged(pr, stored[pr.Number], previews) {
			queue = append(queue, pr.Number)
		}
		delete(stored, pr.Number)
	}
	for number := range stored { // closed since: missing from the list
		queue = append(queue, number)
	}
	for _, number := range queue {
		if err := ghsync.EnqueuePRPreview(ctx, s.pool, inst, repo, number); err != nil {
			return etag, err
		}
	}
	return newETag, nil
}

// prChanged reports whether an open PR differs from its stored tasks: a
// new head, a skip label on a preview, or no task where previews would
// make one.
func prChanged(pr gitprovider.PR, rows []storedPR, previews bool) bool {
	skip := skipPreview(pr.Labels)
	if len(rows) == 0 {
		return previews && !skip
	}
	for _, r := range rows {
		if r.head != pr.HeadSHA || (r.kind == "pr" && skip) {
			return true
		}
	}
	return false
}
