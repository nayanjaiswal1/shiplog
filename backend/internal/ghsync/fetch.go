package ghsync

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
)

const (
	fileWorkers    = 6
	maxBodyBytes   = 64 << 10
	runTagsPerSync = 10 // CI runs are fetched for at most this many newest tags per sync
)

type cursor struct {
	etag  string
	since *time.Time
}

func (s *Syncer) loadCursor(ctx context.Context, repoID, resource string) (cursor, error) {
	var c cursor
	err := s.pool.QueryRow(ctx, `SELECT etag, since FROM sync_cursors WHERE repo_id = $1 AND resource = $2`, repoID, resource).
		Scan(&c.etag, &c.since)
	if errors.Is(err, pgx.ErrNoRows) {
		return cursor{}, nil
	}
	if err != nil {
		return c, fmt.Errorf("load cursor %s: %w", resource, err)
	}
	return c, nil
}

func (s *Syncer) saveCursor(ctx context.Context, repoID, resource string, c cursor) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO sync_cursors (repo_id, resource, etag, since) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (repo_id, resource) DO UPDATE SET etag = EXCLUDED.etag, since = EXCLUDED.since`,
		repoID, resource, c.etag, c.since)
	if err != nil {
		return fmt.Errorf("save cursor %s: %w", resource, err)
	}
	return nil
}

func (s *Syncer) syncRepo(ctx context.Context, gh *github.Client, r projects.Repo, st *Stats) error {
	owner, name, _ := strings.Cut(r.FullName, "/")
	meta, err := gh.Repository(ctx, owner, name)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `UPDATE repos SET default_branch = $2 WHERE id = $1`, r.ID, meta.DefaultBranch); err != nil {
		return fmt.Errorf("update repo: %w", err)
	}
	base := "/repos/" + r.FullName
	if err := s.syncPulls(ctx, gh, r.ID, base, st); err != nil {
		return fmt.Errorf("pulls: %w", err)
	}
	if err := s.syncTags(ctx, gh, r.ID, base, st); err != nil {
		return fmt.Errorf("tags: %w", err)
	}
	if err := s.syncIssues(ctx, gh, r.ID, base, st); err != nil {
		return fmt.Errorf("issues: %w", err)
	}
	if err := s.syncRuns(ctx, gh, r.ID, base, st); err != nil {
		return fmt.Errorf("runs: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE repos SET synced_at = now() WHERE id = $1`, r.ID); err != nil {
		return fmt.Errorf("mark synced: %w", err)
	}
	return nil
}

// syncPulls walks closed PRs newest-updated first and stops at the first one
// not updated since the last sync. The first page is conditional (ETag), so an
// unchanged repo costs one free request.
func (s *Syncer) syncPulls(ctx context.Context, gh *github.Client, repoID, base string, st *Stats) error {
	cur, err := s.loadCursor(ctx, repoID, "pulls")
	if err != nil {
		return err
	}
	next := base + "/pulls?state=closed&sort=updated&direction=desc&per_page=100"
	etag := cur.etag
	var newest *time.Time
	var merged []github.PullRequest
	firstETag := ""
walk:
	for page := 0; next != ""; page++ {
		var prs []github.PullRequest
		res, err := gh.Get(ctx, next, etag, &prs)
		if err != nil {
			return err
		}
		if res.NotModified {
			return nil
		}
		if page == 0 {
			firstETag = res.ETag
		}
		etag = ""
		for _, pr := range prs {
			if cur.since != nil && !pr.UpdatedAt.After(*cur.since) {
				break walk
			}
			if newest == nil || pr.UpdatedAt.After(*newest) {
				t := pr.UpdatedAt
				newest = &t
			}
			if pr.MergedAt != nil {
				merged = append(merged, pr)
			}
		}
		next = res.Next
	}

	// Files per PR, a few at a time.
	sem := make(chan struct{}, fileWorkers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for _, pr := range merged {
		wg.Add(1)
		sem <- struct{}{}
		go func(pr github.PullRequest) {
			defer wg.Done()
			defer func() { <-sem }()
			err := s.storePull(ctx, gh, repoID, base, pr)
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}(pr)
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr // cursor unchanged: the next sync retries these PRs
	}
	st.PRs += len(merged)
	if newest == nil {
		newest = cur.since
	}
	return s.saveCursor(ctx, repoID, "pulls", cursor{etag: firstETag, since: newest})
}

func (s *Syncer) storePull(ctx context.Context, gh *github.Client, repoID, base string, pr github.PullRequest) error {
	var files []github.PRFile
	next := fmt.Sprintf("%s/pulls/%d/files?per_page=100", base, pr.Number)
	for next != "" {
		var page []github.PRFile
		res, err := gh.Get(ctx, next, "", &page)
		if err != nil {
			return fmt.Errorf("files of #%d: %w", pr.Number, err)
		}
		files = append(files, page...)
		next = res.Next
	}
	labels := make([]string, 0, len(pr.Labels))
	for _, l := range pr.Labels {
		labels = append(labels, l.Name)
	}
	adds, dels := 0, 0
	for _, f := range files {
		adds += f.Additions
		dels += f.Deletions
	}
	body := pr.Body
	if len(body) > maxBodyBytes {
		body = body[:maxBodyBytes]
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO pull_requests (repo_id, number, title, body, author, url, labels, merged_at, merge_sha, additions, deletions)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			 ON CONFLICT (repo_id, number) DO UPDATE SET title = EXCLUDED.title, body = EXCLUDED.body, author = EXCLUDED.author,
			   url = EXCLUDED.url, labels = EXCLUDED.labels, merged_at = EXCLUDED.merged_at, merge_sha = EXCLUDED.merge_sha,
			   additions = EXCLUDED.additions, deletions = EXCLUDED.deletions`,
			repoID, pr.Number, pr.Title, body, pr.User.Login, pr.HTMLURL, labels, *pr.MergedAt, pr.MergeCommitSHA, adds, dels,
		); err != nil {
			return fmt.Errorf("upsert #%d: %w", pr.Number, err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pr_files WHERE repo_id = $1 AND pr_number = $2`, repoID, pr.Number); err != nil {
			return fmt.Errorf("clear files of #%d: %w", pr.Number, err)
		}
		// The files API can repeat a path across pages; keep one row per path.
		rows := make([][]any, 0, len(files))
		seen := make(map[string]bool, len(files))
		for _, f := range files {
			if !seen[f.Filename] {
				seen[f.Filename] = true
				rows = append(rows, []any{repoID, pr.Number, f.Filename, f.Status, f.Additions, f.Deletions})
			}
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"pr_files"},
			[]string{"repo_id", "pr_number", "path", "status", "additions", "deletions"}, pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("store files of #%d: %w", pr.Number, err)
		}
		return nil
	})
}

type storedTag struct{ sha, prev string }

// syncTags stores version tags and, for each, the commits it adds over the
// previous version tag. A tag is refetched only when its commit or its
// predecessor changed.
func (s *Syncer) syncTags(ctx context.Context, gh *github.Client, repoID, base string, st *Stats) error {
	cur, err := s.loadCursor(ctx, repoID, "tags")
	if err != nil {
		return err
	}
	var all []github.Tag
	next, etag, firstETag := base+"/tags?per_page=100", cur.etag, ""
	for page := 0; next != ""; page++ {
		var tags []github.Tag
		res, err := gh.Get(ctx, next, etag, &tags)
		if err != nil {
			return err
		}
		if res.NotModified {
			return nil
		}
		if page == 0 {
			firstETag = res.ETag
		}
		etag = ""
		all = append(all, tags...)
		next = res.Next
	}

	shaByName := map[string]string{}
	var names []string
	for _, t := range all {
		if core.IsVersionTag(t.Name) {
			shaByName[t.Name] = t.Commit.SHA
			names = append(names, t.Name)
		}
	}
	names = core.SortVersions(names)

	stored := map[string]storedTag{}
	rows, err := s.pool.Query(ctx, `SELECT name, sha, prev_tag FROM tags WHERE repo_id = $1`, repoID)
	if err != nil {
		return fmt.Errorf("load tags: %w", err)
	}
	for rows.Next() {
		var n string
		var t storedTag
		if err := rows.Scan(&n, &t.sha, &t.prev); err != nil {
			rows.Close()
			return fmt.Errorf("scan tags: %w", err)
		}
		stored[n] = t
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load tags: %w", err)
	}

	for i, name := range names {
		prev := ""
		if i > 0 {
			prev = names[i-1]
		}
		sha := shaByName[name]
		if old, ok := stored[name]; ok && old.sha == sha && old.prev == prev {
			continue
		}
		if err := s.storeTag(ctx, gh, repoID, base, name, sha, prev); err != nil {
			return err
		}
		st.Tags++
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM tags WHERE repo_id = $1 AND NOT (name = ANY($2))`, repoID, names); err != nil {
		return fmt.Errorf("prune tags: %w", err)
	}
	return s.saveCursor(ctx, repoID, "tags", cursor{etag: firstETag})
}

func (s *Syncer) storeTag(ctx context.Context, gh *github.Client, repoID, base, name, sha, prev string) error {
	var c github.Commit
	if _, err := gh.Get(ctx, base+"/commits/"+sha, "", &c); err != nil {
		return fmt.Errorf("commit of %s: %w", name, err)
	}
	var commits []github.Commit
	if prev != "" {
		next := base + "/compare/" + url.PathEscape(prev) + "..." + url.PathEscape(name) + "?per_page=100"
		total := -1
		for next != "" {
			var cmp github.Comparison
			res, err := gh.Get(ctx, next, "", &cmp)
			if err != nil {
				return fmt.Errorf("compare %s...%s: %w", prev, name, err)
			}
			total = cmp.TotalCommits
			commits = append(commits, cmp.Commits...)
			next = res.Next
		}
		if len(commits) < total {
			return fmt.Errorf("compare %s...%s returned %d of %d commits", prev, name, len(commits), total)
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO tags (repo_id, name, sha, committed_at, prev_tag) VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (repo_id, name) DO UPDATE SET sha = EXCLUDED.sha, committed_at = EXCLUDED.committed_at, prev_tag = EXCLUDED.prev_tag`,
			repoID, name, sha, c.Commit.Committer.Date, prev); err != nil {
			return fmt.Errorf("upsert tag %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM tag_commits WHERE repo_id = $1 AND tag = $2`, repoID, name); err != nil {
			return fmt.Errorf("clear commits of %s: %w", name, err)
		}
		rows := make([][]any, 0, len(commits))
		seen := map[string]bool{}
		for _, c := range commits {
			if seen[c.SHA] {
				continue
			}
			seen[c.SHA] = true
			first, _, _ := strings.Cut(c.Commit.Message, "\n")
			rows = append(rows, []any{repoID, name, c.SHA, first})
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"tag_commits"}, []string{"repo_id", "tag", "sha", "message"}, pgx.CopyFromRows(rows)); err != nil {
			return fmt.Errorf("store commits of %s: %w", name, err)
		}
		return nil
	})
}

// syncIssues fetches issues updated since the last sync (the issues endpoint
// also returns PRs; those are skipped).
func (s *Syncer) syncIssues(ctx context.Context, gh *github.Client, repoID, base string, st *Stats) error {
	cur, err := s.loadCursor(ctx, repoID, "issues")
	if err != nil {
		return err
	}
	next := base + "/issues?state=all&sort=updated&direction=asc&per_page=100"
	if cur.since != nil {
		next += "&since=" + url.QueryEscape(cur.since.UTC().Format(time.RFC3339))
	}
	newest := cur.since
	for next != "" {
		var issues []github.Issue
		res, err := gh.Get(ctx, next, "", &issues)
		if err != nil {
			return err
		}
		batch := &pgx.Batch{}
		for _, is := range issues {
			if newest == nil || is.UpdatedAt.After(*newest) {
				t := is.UpdatedAt
				newest = &t
			}
			if len(is.PullRequest) > 0 && string(is.PullRequest) != "null" {
				continue
			}
			labels := make([]string, 0, len(is.Labels))
			for _, l := range is.Labels {
				labels = append(labels, l.Name)
			}
			batch.Queue(`INSERT INTO issues (repo_id, number, title, state, state_reason, labels, url, closed_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
				ON CONFLICT (repo_id, number) DO UPDATE SET title = EXCLUDED.title, state = EXCLUDED.state,
				  state_reason = EXCLUDED.state_reason, labels = EXCLUDED.labels, url = EXCLUDED.url,
				  closed_at = EXCLUDED.closed_at, updated_at = EXCLUDED.updated_at`,
				repoID, is.Number, is.Title, is.State, is.StateReason, labels, is.HTMLURL, is.ClosedAt, is.UpdatedAt)
			st.Issues++
		}
		if batch.Len() > 0 {
			if err := s.pool.SendBatch(ctx, batch).Close(); err != nil {
				return fmt.Errorf("store issues: %w", err)
			}
		}
		// Save progress per page: a sync stopped midway resumes here.
		if err := s.saveCursor(ctx, repoID, "issues", cursor{since: newest}); err != nil {
			return err
		}
		next = res.Next
	}
	return nil
}

// syncRuns fetches CI runs at the newest version tags whose runs are missing
// or not yet completed.
func (s *Syncer) syncRuns(ctx context.Context, gh *github.Client, repoID, base string, st *Stats) error {
	rows, err := s.pool.Query(ctx,
		`SELECT t.name, t.sha FROM tags t
		 WHERE t.repo_id = $1 AND (
		   NOT EXISTS (SELECT 1 FROM workflow_runs w WHERE w.repo_id = t.repo_id AND w.head_sha = t.sha)
		   OR EXISTS (SELECT 1 FROM workflow_runs w WHERE w.repo_id = t.repo_id AND w.head_sha = t.sha AND w.status <> 'completed'))
		 ORDER BY t.committed_at DESC LIMIT $2`, repoID, runTagsPerSync)
	if err != nil {
		return fmt.Errorf("pick tags: %w", err)
	}
	type tagSHA struct{ name, sha string }
	tags, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tagSHA, error) {
		var t tagSHA
		return t, r.Scan(&t.name, &t.sha)
	})
	if err != nil {
		return fmt.Errorf("pick tags: %w", err)
	}
	for _, t := range tags {
		var out struct {
			Runs []github.WorkflowRun `json:"workflow_runs"`
		}
		if _, err := gh.Get(ctx, base+"/actions/runs?per_page=100&head_sha="+t.sha, "", &out); err != nil {
			return fmt.Errorf("runs at %s: %w", t.name, err)
		}
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM workflow_runs WHERE repo_id = $1 AND head_sha = $2`, repoID, t.sha); err != nil {
				return err
			}
			for _, run := range out.Runs {
				if _, err := tx.Exec(ctx,
					`INSERT INTO workflow_runs (repo_id, id, name, head_sha, status, conclusion, url, created_at)
					 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (repo_id, id) DO NOTHING`,
					repoID, run.ID, run.Name, run.HeadSHA, run.Status, run.Conclusion, run.HTMLURL, run.CreatedAt); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("store runs at %s: %w", t.name, err)
		}
		st.Runs += len(out.Runs)
	}
	return nil
}
