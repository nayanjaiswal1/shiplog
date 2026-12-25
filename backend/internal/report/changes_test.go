package report

import (
	"context"
	"errors"
	"testing"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
)

func TestChangesPagesEveryMergedPROnce(t *testing.T) {
	pool := dbtest.New(t, migrations.FS)
	ctx := context.Background()
	var ws, project, other string
	var repos []projects.Repo
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('w') RETURNING id::text`).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	for slug, dst := range map[string]*string{"app": &project, "other": &other} {
		if err := pool.QueryRow(ctx, `INSERT INTO projects (slug, name, workspace_id) VALUES ($1, $1, $2) RETURNING id::text`, slug, ws).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []struct{ project, name string }{{project, "acme/api"}, {project, "acme/web"}, {other, "acme/secret"}} {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO repos (project_id, full_name) VALUES ($1, $2) RETURNING id::text`, r.project, r.name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		dbtest.Exec(t, pool, `INSERT INTO pull_requests (repo_id, number, title, body, author, url, labels, merged_at, merge_sha, additions, deletions)
			SELECT $1, n, 'feat: x', '## In plain words' || chr(10) || 'PR ' || n, 'me', 'u', '{}',
			       '2026-01-01'::timestamptz + (n / 4) * interval '1 hour', 'sha', 1, 1 FROM generate_series(1, 25) n`, id)
		if r.project == project {
			repos = append(repos, projects.Repo{ID: id, FullName: r.name})
		}
	}
	rp := New(pool)
	p := projects.Project{ID: project, Repos: repos}
	seen := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		items, next, err := rp.Changes(ctx, p, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for i, c := range items {
			key := c.Repo + c.URL + c.Summary
			if seen[key] || c.Repo == "acme/secret" || c.Summary == "" {
				t.Fatalf("page %d: unexpected %+v", page, c)
			}
			if i > 0 && c.MergedAt.After(items[i-1].MergedAt) {
				t.Fatalf("page %d is not newest first", page)
			}
			seen[key] = true
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if len(seen) != 50 {
		t.Fatalf("saw %d changes, want 50", len(seen))
	}
	if _, _, err := rp.Changes(ctx, p, "nonsense"); !errors.Is(err, ErrInput) {
		t.Fatalf("bad cursor: %v", err)
	}
}
