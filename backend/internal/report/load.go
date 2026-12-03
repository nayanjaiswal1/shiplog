// Package report answers questions about a synced project from the stored
// facts: compare two releases, one change, one feature.
package report

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
)

// ErrInput marks a bad request (unknown tag, bad range); its text is user-facing.
var ErrInput = errors.New("report: invalid input")

type inputError struct{ msg string }

func (e inputError) Error() string        { return e.msg }
func (e inputError) Is(target error) bool { return target == ErrInput }

func inputErr(format string, a ...any) error { return inputError{fmt.Sprintf(format, a...)} }

// Reports reads the stored facts of projects.
type Reports struct{ pool *pgxpool.Pool }

// New returns Reports.
func New(pool *pgxpool.Pool) *Reports { return &Reports{pool: pool} }

// loadPRs loads PRs of one repo matching cond (a SQL condition on table alias
// p with $1 = repo id and further args), with files and linked issues. File
// classes come from the project's rules so they follow the current settings.
func (rp *Reports) loadPRs(ctx context.Context, rules *core.Rules, repo projects.Repo, cond string, args ...any) ([]*core.PR, error) {
	all := append([]any{repo.ID}, args...)
	rows, err := rp.pool.Query(ctx,
		`SELECT p.number, p.title, p.author, p.url, p.labels, p.merged_at, p.merge_sha,
		        p.type, p.scope, p.breaking, p.type_rule, p.feature, p.feature_rule, p.release_tag, p.release_rule
		 FROM pull_requests p WHERE p.repo_id = $1 AND `+cond, all...)
	if err != nil {
		return nil, fmt.Errorf("report: load prs: %w", err)
	}
	prs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*core.PR, error) {
		pr := &core.PR{Repo: repo.FullName, Files: []core.File{}, Issues: []core.IssueLink{}}
		return pr, r.Scan(&pr.Number, &pr.Title, &pr.Author, &pr.URL, &pr.Labels, &pr.MergedAt, &pr.MergeSHA,
			&pr.Class.Type, &pr.Class.Scope, &pr.Class.Breaking, &pr.Class.Rule,
			&pr.Feature.Target, &pr.Feature.Rule, &pr.Release.Target, &pr.Release.Rule)
	})
	if err != nil {
		return nil, fmt.Errorf("report: scan prs: %w", err)
	}
	if len(prs) == 0 {
		return prs, nil
	}
	byNum := make(map[int]*core.PR, len(prs))
	nums := make([]int, len(prs))
	for i, pr := range prs {
		byNum[pr.Number] = pr
		nums[i] = pr.Number
	}
	rows, err = rp.pool.Query(ctx,
		`SELECT pr_number, path, status, additions, deletions FROM pr_files
		 WHERE repo_id = $1 AND pr_number = ANY($2) ORDER BY pr_number, path`, repo.ID, nums)
	if err != nil {
		return nil, fmt.Errorf("report: load files: %w", err)
	}
	for rows.Next() {
		var n int
		var f core.File
		if err := rows.Scan(&n, &f.Path, &f.Status, &f.Additions, &f.Deletions); err != nil {
			rows.Close()
			return nil, fmt.Errorf("report: scan file: %w", err)
		}
		f.Class = rules.ClassifyFile(f.Path)
		byNum[n].Files = append(byNum[n].Files, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("report: load files: %w", err)
	}
	rows, err = rp.pool.Query(ctx,
		`SELECT pr_number, issue_number, rule FROM pr_issues WHERE repo_id = $1 AND pr_number = ANY($2) ORDER BY 1, 2`,
		repo.ID, nums)
	if err != nil {
		return nil, fmt.Errorf("report: load issue links: %w", err)
	}
	for rows.Next() {
		var n int
		var l core.IssueLink
		if err := rows.Scan(&n, &l.Number, &l.Rule); err != nil {
			rows.Close()
			return nil, fmt.Errorf("report: scan issue link: %w", err)
		}
		byNum[n].Issues = append(byNum[n].Issues, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("report: load issue links: %w", err)
	}
	return prs, nil
}

// repoTags returns a repo's version tag names and their commit SHAs.
func (rp *Reports) repoTags(ctx context.Context, repoID string) (map[string]string, error) {
	rows, err := rp.pool.Query(ctx, `SELECT name, sha FROM tags WHERE repo_id = $1`, repoID)
	if err != nil {
		return nil, fmt.Errorf("report: load tags: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var n, sha string
		if err := rows.Scan(&n, &sha); err != nil {
			return nil, fmt.Errorf("report: scan tag: %w", err)
		}
		out[n] = sha
	}
	return out, rows.Err()
}

// Versions lists the project's version tags across repos, newest first.
func (rp *Reports) Versions(ctx context.Context, p projects.Project) ([]string, error) {
	ids := repoIDs(p)
	rows, err := rp.pool.Query(ctx, `SELECT DISTINCT name FROM tags WHERE repo_id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("report: versions: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("report: versions: %w", err)
	}
	sorted := core.SortVersions(names)
	out := make([]string, 0, len(sorted))
	for i := len(sorted) - 1; i >= 0; i-- {
		out = append(out, sorted[i])
	}
	return out, nil
}

func repoIDs(p projects.Project) []string {
	ids := make([]string, len(p.Repos))
	for i, r := range p.Repos {
		ids[i] = r.ID
	}
	return ids
}

// findRepo matches "owner/name" case-insensitively; with one repo it may be "".
func findRepo(p projects.Project, name string) (projects.Repo, error) {
	if name == "" && len(p.Repos) == 1 {
		return p.Repos[0], nil
	}
	for _, r := range p.Repos {
		if strings.EqualFold(r.FullName, name) {
			return r, nil
		}
	}
	if name == "" {
		return projects.Repo{}, inputErr("this project has several repos; say which one")
	}
	return projects.Repo{}, inputErr("repo %q is not part of project %q", name, p.Slug)
}
