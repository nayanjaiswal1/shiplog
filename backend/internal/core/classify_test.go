package core

import (
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
)

// Titles, labels and paths are made up, in the shapes real pull requests use.
func TestClassify(t *testing.T) {
	cases := []struct {
		title    string
		labels   []string
		files    []string
		body     string
		typ      string
		scope    string
		rule     string
		breaking bool
	}{
		{title: "feat(frontend): infinite scroll for the note list (#392)", typ: "feat", scope: "frontend", rule: RuleConventional},
		{title: "fix(search): cast the result cursor id to bigint", typ: "fix", scope: "search", rule: RuleConventional},
		{title: "feat(tags,export): export notes by tag", typ: "feat", scope: "tags", rule: RuleConventional},
		{title: "feat: capture the device time zone for reminder emails", typ: "feat", rule: RuleConventional},
		{title: "perf(sync): slim save-note flow", typ: "perf", scope: "sync", rule: RuleConventional},
		{title: "refactor(api)!: group 60 endpoints into 27", typ: "refactor", scope: "api", rule: RuleConventional, breaking: true},
		{title: "Docs: trim README", typ: "docs", rule: RuleConventional},
		{title: "Bump golang.org/x/net from 0.33.0 to 0.36.0 in /backend", labels: []string{"dependencies", "go"}, typ: "chore", rule: RuleLabel},
		{title: "Fix note content styling; shared notes skip title/metadata", typ: "fix", rule: RuleTitleVerb},
		{title: "Add a deploy runbook", typ: "feat", rule: RuleTitleVerb},
		{title: "Restyle pinned note cards", files: []string{"frontend/components/notes/pinned-card.tsx"}, typ: "", rule: ""},
		{title: "Wiki: paginate version history", files: []string{"docs/wiki.md", "README.md"}, typ: "docs", rule: RulePaths},
		{title: "feat(auth): drop legacy cookie", body: "BREAKING CHANGE: old sessions end", typ: "feat", scope: "auth", rule: RuleConventional, breaking: true},
	}
	r := NewRules(manifest.Settings{})
	for _, c := range cases {
		pr := &PR{Title: c.title, Labels: c.labels, Body: c.body}
		for _, f := range c.files {
			pr.Files = append(pr.Files, File{Path: f})
		}
		r.Classify(pr)
		if pr.Class.Type != c.typ || pr.Class.Scope != c.scope || pr.Class.Rule != c.rule || pr.Class.Breaking != c.breaking {
			t.Errorf("%q: got %+v, want type=%q scope=%q rule=%q breaking=%v", c.title, pr.Class, c.typ, c.scope, c.rule, c.breaking)
		}
	}
}

func TestClassifyFile(t *testing.T) {
	r := NewRules(manifest.Settings{Overrides: manifest.Overrides{Tests: []string{"examples/**/verify.sh"}}})
	cases := map[string]string{
		"backend/internal/auth/sessions_db_test.go": ClassTest,
		"frontend/lib/debounced-saver.test.ts":      ClassTest,
		"examples/todo/verify.sh":                   ClassTest,
		"backend/db/fixtures/dev_seed.sql":          ClassTest,
		"docs/frontend-gotchas.md":                  ClassDoc,
		"CLAUDE.md":                                 ClassDoc,
		".github/workflows/ci.yml":                  ClassConfig,
		"frontend/package.json":                     ClassConfig,
		"backend/Dockerfile.worker":                 ClassConfig,
		"frontend/next.config.ts":                   ClassConfig,
		"backend/internal/notes/handler.go":         ClassCode,
		"frontend/components/notes/note-card.tsx":   ClassCode,
	}
	for path, want := range cases {
		if got := r.ClassifyFile(path); got != want {
			t.Errorf("%s: got %s want %s", path, got, want)
		}
	}
}

func TestLinkFeature(t *testing.T) {
	r := NewRules(manifest.Settings{
		Components: map[string]string{"backend": "backend/**", "frontend": "frontend/**"},
		Overrides:  manifest.Overrides{Features: map[string]string{"accounts": "auth"}},
	})
	cases := []struct {
		pr   PR
		want Link
	}{
		{PR{Title: "feat(accounts): switcher"}, Link{"auth", RuleScope}},
		{PR{Title: "feat(ui): x", Labels: []string{"feature:billing"}}, Link{"billing", RuleLabel}},
		{PR{Title: "Restyle cards", Files: []File{{Path: "frontend/a.tsx"}, {Path: "frontend/b.tsx"}, {Path: "backend/x.go"}}}, Link{"frontend", RuleComponent}},
		{PR{Title: "Restyle cards", Files: []File{{Path: "README.md"}}}, Link{}},
	}
	for _, c := range cases {
		pr := c.pr
		r.Classify(&pr)
		r.LinkFeature(&pr)
		if pr.Feature != c.want {
			t.Errorf("%q: got %+v want %+v", pr.Title, pr.Feature, c.want)
		}
	}
}

func TestLinkIssues(t *testing.T) {
	pr := &PR{Repo: "acme/notes", Number: 9, Body: "Fixes #12, closes acme/notes#13 and resolves other/repo#14. Refs #15. fixes #12 again. Fixes #9"}
	LinkIssues(pr)
	if len(pr.Issues) != 2 || pr.Issues[0].Number != 12 || pr.Issues[1].Number != 13 || pr.Issues[0].Rule != RuleClosingKeyword {
		t.Fatalf("got %+v", pr.Issues)
	}
}

func TestLinkReleases(t *testing.T) {
	squash := &PR{Number: 392, MergeSHA: "bcfdfe0"}
	merged := &PR{Number: 388, MergeSHA: "m388"}
	rebased := &PR{Number: 393, MergeSHA: "gone"}
	later := &PR{Number: 400, MergeSHA: "x400"}
	tags := []TagRange{
		{Name: "v0.4.0", Commits: []Commit{
			{SHA: "bcfdfe0", Message: "feat(frontend): infinite scroll for the note list (#392)"},
			{SHA: "m388", Message: "Merge pull request #388 from a/b"},
			{SHA: "r1", Message: "fix(search): cast the result cursor id to bigint (#393)\n\nbody"},
		}},
		{Name: "pre-storage-cutover", Commits: []Commit{{SHA: "x400"}}},
		{Name: "v0.3.0", Commits: []Commit{{SHA: "old", Message: "chore: x (#392)"}}},
	}
	LinkReleases([]*PR{squash, merged, rebased, later}, tags)
	want := map[*PR]Link{
		squash:  {"v0.3.0", RuleCommitMessage}, // earliest tag wins
		merged:  {"v0.4.0", RuleMergeSHA},
		rebased: {"v0.4.0", RuleCommitMessage},
		later:   {},
	}
	for pr, w := range want {
		if pr.Release != w {
			t.Errorf("#%d: got %+v want %+v", pr.Number, pr.Release, w)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	got := SortVersions([]string{"v0.10.0", "v0.2.0", "v1.0.0-rc.2", "v1.0.0", "v1.0.0-rc.10", "pre-storage-cutover", "v1.0.0-alpha"})
	want := []string{"v0.2.0", "v0.10.0", "v1.0.0-alpha", "v1.0.0-rc.2", "v1.0.0-rc.10", "v1.0.0"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}
