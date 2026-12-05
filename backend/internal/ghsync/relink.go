package ghsync

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
)

// Relink re-derives type, scope, feature, release and closed issues for every
// PR of the project from the stored facts and the project's current settings,
// and writes back the rows that changed. Returns how many PRs changed.
//
// ponytail: recomputes the whole project each sync; fine for thousands of
// PRs, make it incremental (new PRs + new tags only) for very large repos.
func (s *Syncer) Relink(ctx context.Context, p projects.Project) (int, error) {
	rules := core.NewRules(p.Settings)
	changed := 0
	for _, r := range p.Repos {
		n, err := s.relinkRepo(ctx, rules, r)
		if err != nil {
			return changed, fmt.Errorf("relink %s: %w", r.FullName, err)
		}
		changed += n
	}
	return changed, nil
}

type derived struct {
	typ, scope, typeRule, feature, featureRule, release, releaseRule string
	breaking                                                         bool
}

// relinkRepo relinks one repo in a transaction holding a lock on it, so a
// webhook sync and a project sync of the same repo relink one at a time.
func (s *Syncer) relinkRepo(ctx context.Context, rules *core.Rules, r projects.Repo) (int, error) {
	var changed int
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, r.ID); err != nil {
			return fmt.Errorf("lock repo: %w", err)
		}
		var err error
		changed, err = relinkTx(ctx, tx, rules, r)
		return err
	})
	return changed, err
}

func relinkTx(ctx context.Context, tx pgx.Tx, rules *core.Rules, r projects.Repo) (int, error) {
	rows, err := tx.Query(ctx,
		`SELECT number, title, body, labels, merge_sha, merged_at,
		        type, scope, breaking, type_rule, feature, feature_rule, release_tag, release_rule
		 FROM pull_requests WHERE repo_id = $1`, r.ID)
	if err != nil {
		return 0, fmt.Errorf("load prs: %w", err)
	}
	prs := map[int]*core.PR{}
	before := map[int]derived{}
	for rows.Next() {
		pr := &core.PR{Repo: r.FullName}
		var d derived
		if err := rows.Scan(&pr.Number, &pr.Title, &pr.Body, &pr.Labels, &pr.MergeSHA, &pr.MergedAt,
			&d.typ, &d.scope, &d.breaking, &d.typeRule, &d.feature, &d.featureRule, &d.release, &d.releaseRule); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan pr: %w", err)
		}
		prs[pr.Number] = pr
		before[pr.Number] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("load prs: %w", err)
	}

	rows, err = tx.Query(ctx, `SELECT pr_number, path, status FROM pr_files WHERE repo_id = $1`, r.ID)
	if err != nil {
		return 0, fmt.Errorf("load files: %w", err)
	}
	for rows.Next() {
		var n int
		var f core.File
		if err := rows.Scan(&n, &f.Path, &f.Status); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan file: %w", err)
		}
		if pr := prs[n]; pr != nil {
			pr.Files = append(pr.Files, f)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("load files: %w", err)
	}

	tags, err := LoadTagRanges(ctx, tx, r.ID)
	if err != nil {
		return 0, err
	}

	list := make([]*core.PR, 0, len(prs))
	for _, pr := range prs {
		rules.Classify(pr)
		rules.LinkFeature(pr)
		core.LinkIssues(pr)
		list = append(list, pr)
	}
	core.LinkReleases(list, tags)

	changed := 0
	batch := &pgx.Batch{}
	for _, pr := range list {
		after := derived{pr.Class.Type, pr.Class.Scope, pr.Class.Rule, pr.Feature.Target, pr.Feature.Rule,
			pr.Release.Target, pr.Release.Rule, pr.Class.Breaking}
		if after == before[pr.Number] {
			continue
		}
		changed++
		batch.Queue(`UPDATE pull_requests SET type = $3, scope = $4, breaking = $5, type_rule = $6,
			feature = $7, feature_rule = $8, release_tag = $9, release_rule = $10
			WHERE repo_id = $1 AND number = $2`,
			r.ID, pr.Number, after.typ, after.scope, after.breaking, after.typeRule,
			after.feature, after.featureRule, after.release, after.releaseRule)
	}
	batch.Queue(`DELETE FROM pr_issues WHERE repo_id = $1`, r.ID)
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return 0, fmt.Errorf("write links: %w", err)
	}
	var issueRows [][]any
	for _, pr := range list {
		for _, is := range pr.Issues {
			issueRows = append(issueRows, []any{r.ID, pr.Number, is.Number, is.Rule})
		}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"pr_issues"},
		[]string{"repo_id", "pr_number", "issue_number", "rule"}, pgx.CopyFromRows(issueRows)); err != nil {
		return 0, fmt.Errorf("write issue links: %w", err)
	}
	return changed, nil
}

// LoadTagRanges loads a repo's version tags with their commit ranges.
func LoadTagRanges(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, repoID string) ([]core.TagRange, error) {
	rows, err := q.Query(ctx,
		`SELECT t.name, t.sha, t.committed_at, c.sha, c.message
		 FROM tags t LEFT JOIN tag_commits c ON c.repo_id = t.repo_id AND c.tag = t.name
		 WHERE t.repo_id = $1`, repoID)
	if err != nil {
		return nil, fmt.Errorf("load tags: %w", err)
	}
	defer rows.Close()
	byName := map[string]*core.TagRange{}
	var order []string
	for rows.Next() {
		var t core.TagRange
		var sha, msg *string
		if err := rows.Scan(&t.Name, &t.SHA, &t.Date, &sha, &msg); err != nil {
			return nil, fmt.Errorf("scan tag: %w", err)
		}
		tr := byName[t.Name]
		if tr == nil {
			tr = &t
			byName[t.Name] = tr
			order = append(order, t.Name)
		}
		if sha != nil {
			tr.Commits = append(tr.Commits, core.Commit{SHA: *sha, Message: *msg})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load tags: %w", err)
	}
	out := make([]core.TagRange, 0, len(order))
	for _, n := range order {
		out = append(out, *byName[n])
	}
	return core.SortTags(out), nil
}
