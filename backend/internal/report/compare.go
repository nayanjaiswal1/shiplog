package report

import (
	"context"
	"fmt"
	"slices"

	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
)

// Compare reports what changed between two versions of a project: per repo,
// the PRs released after from up to and including to.
func (rp *Reports) Compare(ctx context.Context, p projects.Project, from, to string) (core.Result, error) {
	if !core.IsVersionTag(from) || !core.IsVersionTag(to) {
		return core.Result{}, inputErr("from and to must be version tags such as v1.2.0")
	}
	if core.CompareVersions(from, to) >= 0 {
		return core.Result{}, inputErr("from (%s) must be an older version than to (%s)", from, to)
	}
	rules := core.NewRules(p.Settings)
	in := core.CompareInput{Project: p.Slug, From: from, To: to, ShippedBefore: map[string]bool{}}
	found := false
	for _, repo := range p.Repos {
		rr, err := rp.repoRange(ctx, rules, repo, from, to)
		if err != nil {
			return core.Result{}, err
		}
		found = found || rr.Skipped == ""
		in.Repos = append(in.Repos, rr)
	}
	if !found {
		return core.Result{}, inputErr("no repo in %q has tag %s; sync the project or pick another version", p.Slug, to)
	}
	for _, repo := range p.Repos {
		if err := rp.shippedBefore(ctx, repo, from, in.ShippedBefore); err != nil {
			return core.Result{}, err
		}
	}
	return core.Compare(in), nil
}

func (rp *Reports) repoRange(ctx context.Context, rules *core.Rules, repo projects.Repo, from, to string) (core.RepoRange, error) {
	rr := core.RepoRange{Repo: repo.FullName, PRs: []*core.PR{}, Runs: []core.Run{}, OpenIssues: map[int]bool{}}
	tags, err := rp.repoTags(ctx, repo.ID)
	if err != nil {
		return rr, err
	}
	toSHA, ok := tags[to]
	if !ok {
		rr.Skipped = "no tag " + to
		return rr, nil
	}
	rr.ToTag = to
	if _, ok := tags[from]; ok {
		rr.FromTag = from
	}
	var inRange []string
	for name := range tags {
		if core.CompareVersions(name, from) > 0 && core.CompareVersions(name, to) <= 0 {
			inRange = append(inRange, name)
		}
	}
	rr.PRs, err = rp.loadPRs(ctx, rules, repo, `p.release_tag = ANY($2)`, inRange)
	if err != nil {
		return rr, err
	}
	rows, err := rp.pool.Query(ctx,
		`SELECT name, status, conclusion, url FROM workflow_runs WHERE repo_id = $1 AND head_sha = $2 ORDER BY name, created_at DESC`,
		repo.ID, toSHA)
	if err != nil {
		return rr, fmt.Errorf("report: runs: %w", err)
	}
	seen := map[string]bool{}
	for rows.Next() {
		var run core.Run
		if err := rows.Scan(&run.Name, &run.Status, &run.Conclusion, &run.URL); err != nil {
			rows.Close()
			return rr, fmt.Errorf("report: scan run: %w", err)
		}
		if !seen[run.Name] { // latest attempt per workflow
			seen[run.Name] = true
			rr.Runs = append(rr.Runs, run)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rr, fmt.Errorf("report: runs: %w", err)
	}
	var linked []int
	for _, pr := range rr.PRs {
		for _, is := range pr.Issues {
			linked = append(linked, is.Number)
		}
	}
	if len(linked) > 0 {
		rows, err := rp.pool.Query(ctx,
			`SELECT number FROM issues WHERE repo_id = $1 AND number = ANY($2) AND state = 'open'`, repo.ID, linked)
		if err != nil {
			return rr, fmt.Errorf("report: open issues: %w", err)
		}
		for rows.Next() {
			var n int
			if err := rows.Scan(&n); err != nil {
				rows.Close()
				return rr, fmt.Errorf("report: scan issue: %w", err)
			}
			rr.OpenIssues[n] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return rr, fmt.Errorf("report: open issues: %w", err)
		}
	}
	return rr, nil
}

// shippedBefore adds the repo's features that had a PR out by version from:
// released in a tag up to from, or (for PRs before the first tag, which have
// no release range) merged before from was tagged.
func (rp *Reports) shippedBefore(ctx context.Context, repo projects.Repo, from string, out map[string]bool) error {
	rows, err := rp.pool.Query(ctx,
		`SELECT p.feature,
		        coalesce(array_agg(DISTINCT p.release_tag) FILTER (WHERE p.release_tag <> ''), '{}'),
		        coalesce(bool_or(p.release_tag = '' AND p.merged_at <= t.committed_at), false)
		 FROM pull_requests p LEFT JOIN tags t ON t.repo_id = p.repo_id AND t.name = $2
		 WHERE p.repo_id = $1 AND p.feature <> '' GROUP BY p.feature`, repo.ID, from)
	if err != nil {
		return fmt.Errorf("report: shipped features: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var feature string
		var tags []string
		var early bool
		if err := rows.Scan(&feature, &tags, &early); err != nil {
			return fmt.Errorf("report: scan shipped: %w", err)
		}
		if early || slices.ContainsFunc(tags, func(t string) bool { return core.CompareVersions(t, from) <= 0 }) {
			out[feature] = true
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("report: shipped features: %w", err)
	}
	return nil
}
