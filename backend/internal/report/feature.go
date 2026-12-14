package report

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
)

// maxFeaturePRs bounds the PR list of a feature status (newest first).
const maxFeaturePRs = 50

// Change loads one PR with its files, links and the rule behind each.
func (rp *Reports) Change(ctx context.Context, p projects.Project, repoName string, number int) (*core.PR, error) {
	repo, err := findRepo(p, repoName)
	if err != nil {
		return nil, err
	}
	prs, err := rp.loadPRs(ctx, core.NewRules(p.Settings), repo, `p.number = $2`, number)
	if err != nil {
		return nil, err
	}
	if len(prs) == 0 {
		return nil, inputErr("no merged PR #%d in %s (is the project synced?)", number, repo.FullName)
	}
	return prs[0], nil
}

// FeatureStatus summarises one feature across the project's repos.
type FeatureStatus struct {
	Feature       string           `json:"feature"`
	FirstRelease  string           `json:"first_release"`
	LatestRelease string           `json:"latest_release"`
	Releases      []string         `json:"releases"`
	TotalPRs      int              `json:"total_prs"`
	Unreleased    int              `json:"unreleased_prs"`
	Tested        bool             `json:"tested"`
	Documented    bool             `json:"documented"`
	OpenIssues    []core.Evidence  `json:"open_issues"`
	PRs           []core.ChangeRef `json:"prs"`
	Truncated     bool             `json:"truncated"`
}

// Features lists the project's feature keys (at most 500), for discovery.
func (rp *Reports) Features(ctx context.Context, p projects.Project) ([]string, error) {
	rows, err := rp.pool.Query(ctx,
		`SELECT DISTINCT feature FROM pull_requests WHERE repo_id = ANY($1) AND feature <> '' ORDER BY 1 LIMIT 500`, repoIDs(p))
	if err != nil {
		return nil, fmt.Errorf("report: features: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("report: features: %w", err)
	}
	return out, nil
}

// Feature reports where a feature stands: when it shipped, whether it has
// tests and docs, open issues linked to it, and its newest PRs.
func (rp *Reports) Feature(ctx context.Context, p projects.Project, feature string) (FeatureStatus, error) {
	feature = strings.ToLower(strings.TrimSpace(feature))
	st := FeatureStatus{Feature: feature, Releases: []string{}, OpenIssues: []core.Evidence{}, PRs: []core.ChangeRef{}}
	rules := core.NewRules(p.Settings)
	var prs []*core.PR
	for _, repo := range p.Repos {
		var total, unreleased int
		if err := rp.pool.QueryRow(ctx,
			`SELECT count(*), count(*) FILTER (WHERE release_tag = '') FROM pull_requests WHERE repo_id = $1 AND feature = $2`,
			repo.ID, feature).Scan(&total, &unreleased); err != nil {
			return st, fmt.Errorf("report: feature counts: %w", err)
		}
		st.TotalPRs += total
		st.Unreleased += unreleased
		if total == 0 {
			continue
		}
		rows, err := rp.pool.Query(ctx,
			`SELECT DISTINCT release_tag FROM pull_requests WHERE repo_id = $1 AND feature = $2 AND release_tag <> ''`, repo.ID, feature)
		if err != nil {
			return st, fmt.Errorf("report: feature releases: %w", err)
		}
		tags, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return st, fmt.Errorf("report: feature releases: %w", err)
		}
		st.Releases = append(st.Releases, tags...)
		// Tests/docs are judged over every PR, not just the newest page.
		var tested, documented bool
		paths, err := rp.featurePaths(ctx, repo.ID, feature)
		if err != nil {
			return st, err
		}
		for _, path := range paths {
			switch rules.ClassifyFile(path) {
			case core.ClassTest:
				tested = true
			case core.ClassDoc:
				documented = true
			}
		}
		st.Tested = st.Tested || tested
		st.Documented = st.Documented || documented

		page, err := rp.loadPRs(ctx, rules, repo, `p.feature = $2 ORDER BY p.merged_at DESC LIMIT $3`, feature, maxFeaturePRs)
		if err != nil {
			return st, err
		}
		prs = append(prs, page...)
		open, err := rp.openFeatureIssues(ctx, repo, feature)
		if err != nil {
			return st, err
		}
		st.OpenIssues = append(st.OpenIssues, open...)
	}
	if st.TotalPRs == 0 {
		return st, inputErr("no PRs are linked to feature %q", feature)
	}
	st.Releases = core.SortVersions(slices.Compact(slices.Sorted(slices.Values(st.Releases))))
	if n := len(st.Releases); n > 0 {
		st.FirstRelease, st.LatestRelease = st.Releases[0], st.Releases[n-1]
	}
	slices.SortFunc(prs, func(a, b *core.PR) int { return b.MergedAt.Compare(a.MergedAt) })
	if len(prs) > maxFeaturePRs {
		prs = prs[:maxFeaturePRs]
	}
	st.Truncated = st.TotalPRs > len(prs)
	for _, pr := range prs {
		st.PRs = append(st.PRs, core.Ref(pr, ""))
	}
	return st, nil
}

func (rp *Reports) featurePaths(ctx context.Context, repoID, feature string) ([]string, error) {
	rows, err := rp.pool.Query(ctx,
		`SELECT DISTINCT f.path FROM pr_files f JOIN pull_requests p ON p.repo_id = f.repo_id AND p.number = f.pr_number
		 WHERE p.repo_id = $1 AND p.feature = $2`, repoID, feature)
	if err != nil {
		return nil, fmt.Errorf("report: feature files: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("report: feature files: %w", err)
	}
	return out, nil
}

func (rp *Reports) openFeatureIssues(ctx context.Context, repo projects.Repo, feature string) ([]core.Evidence, error) {
	rows, err := rp.pool.Query(ctx,
		`SELECT DISTINCT i.number, i.title, i.url FROM issues i
		 JOIN pr_issues l ON l.repo_id = i.repo_id AND l.issue_number = i.number
		 JOIN pull_requests p ON p.repo_id = l.repo_id AND p.number = l.pr_number
		 WHERE i.repo_id = $1 AND p.feature = $2 AND i.state = 'open' ORDER BY i.number LIMIT 50`, repo.ID, feature)
	if err != nil {
		return nil, fmt.Errorf("report: feature issues: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (core.Evidence, error) {
		var n int
		var title, url string
		err := r.Scan(&n, &title, &url)
		return core.Evidence{Kind: "issue", Ref: fmt.Sprintf("%s#%d %s", repo.FullName, n, title), URL: url}, err
	})
	if err != nil {
		return nil, fmt.Errorf("report: feature issues: %w", err)
	}
	return out, nil
}
