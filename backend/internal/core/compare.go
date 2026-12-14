package core

import (
	"slices"
	"strings"
)

// Change categories of a compare.
const (
	CatNew          = "new"
	CatChanged      = "changed"
	CatFixed        = "fixed"
	CatRemoved      = "removed"
	CatOther        = "other"
	CatUnclassified = "unclassified"
)

// maxFilesPerRef bounds the test/doc file lists in one change reference.
const maxFilesPerRef = 20

// RepoRange is one repo's share of a project-level compare.
type RepoRange struct {
	Repo    string
	FromTag string // "" when the repo lacks the tag
	ToTag   string
	Skipped string // why the repo contributes nothing, if it does not
	PRs     []*PR  // PRs released in (FromTag, ToTag]
	Runs    []Run  // CI runs at ToTag's commit
	// OpenIssues lists linked issues that are open now.
	OpenIssues map[int]bool
}

// CompareInput is everything Compare needs; loading it is the caller's job.
type CompareInput struct {
	Project string
	From    string
	To      string
	Repos   []RepoRange
	// ShippedBefore holds the feature keys that already had a merged PR
	// before From, which makes a new feat PR a "changed" rather than "new".
	ShippedBefore map[string]bool
}

// ChangeRef is one PR in a compare result.
type ChangeRef struct {
	Repo        string   `json:"repo"`
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Type        string   `json:"type"`
	Scope       string   `json:"scope"`
	Breaking    bool     `json:"breaking"`
	Category    string   `json:"category"`
	TypeRule    string   `json:"type_rule"`
	Feature     string   `json:"feature"`
	FeatureRule string   `json:"feature_rule"`
	Release     string   `json:"release"`
	ReleaseRule string   `json:"release_rule"`
	Issues      []int    `json:"issues"`
	Tests       []string `json:"tests"`
	TestCount   int      `json:"test_count"`
	Docs        []string `json:"docs"`
	DocCount    int      `json:"doc_count"`
}

// FeatureChange groups a compare's PRs by feature.
type FeatureChange struct {
	Feature    string      `json:"feature"` // "" = not linked to a feature
	New        []ChangeRef `json:"new"`
	Changed    []ChangeRef `json:"changed"`
	Fixed      []ChangeRef `json:"fixed"`
	Removed    []ChangeRef `json:"removed"`
	Other      []ChangeRef `json:"other"`
	Tested     bool        `json:"tested"`
	Documented bool        `json:"documented"`
}

// RepoSummary says what each repo contributed.
type RepoSummary struct {
	Repo    string `json:"repo"`
	FromTag string `json:"from_tag"`
	ToTag   string `json:"to_tag"`
	PRs     int    `json:"prs"`
	Skipped string `json:"skipped,omitempty"`
}

// Summary counts PRs per category.
type Summary struct {
	New          int `json:"new"`
	Changed      int `json:"changed"`
	Fixed        int `json:"fixed"`
	Removed      int `json:"removed"`
	Other        int `json:"other"`
	Unclassified int `json:"unclassified"`
	Total        int `json:"total"`
}

// Result is the answer to "what changed from From to To".
type Result struct {
	Project      string            `json:"project"`
	From         string            `json:"from"`
	To           string            `json:"to"`
	Repos        []RepoSummary     `json:"repos"`
	Summary      Summary           `json:"summary"`
	Features     []FeatureChange   `json:"features"`
	Unclassified []ChangeRef       `json:"unclassified"`
	Gaps         []Gap             `json:"gaps"`
	Rules        map[string]string `json:"rules"`
}

// ruleHelp explains the rule names that appear in a result.
var ruleHelp = map[string]string{
	RuleConventional:   "type/scope parsed from a conventional PR title, e.g. feat(auth): ...",
	RuleLabel:          "taken from a PR label (bug, enhancement, feature:<key>, ...)",
	RuleTitleVerb:      "taken from the title's first word (Fix, Add, ...)",
	RulePaths:          "every changed file is of one class (docs, tests or config)",
	RuleScope:          "feature = the conventional-commit scope (or its override)",
	RuleComponent:      "feature = the shiplog.yml component most code files fall in",
	RuleClosingKeyword: "issue named after a closing keyword in the PR body (fixes #12)",
	RuleMergeSHA:       "the PR's merge commit is between the two tags",
	RuleCommitMessage:  "a commit between the two tags names the PR number",
	"changed_file":     "tests/docs = test or doc files changed by the PR",
}

// Category places one PR.
func Category(pr *PR, shippedBefore map[string]bool) string {
	switch {
	case pr.Class.Type == "":
		return CatUnclassified
	case pr.Class.Breaking || allRemoved(pr.Files):
		return CatRemoved
	case pr.Class.Type == "fix":
		return CatFixed
	case pr.Class.Type == "feat" && pr.Feature.Target != "" && shippedBefore[pr.Feature.Target]:
		return CatChanged
	case pr.Class.Type == "feat":
		return CatNew
	case pr.Class.Type == "refactor" || pr.Class.Type == "perf":
		return CatChanged
	}
	return CatOther
}

// isReleasePR reports a release-please version-bump PR ("autorelease: pending/tagged").
// ponytail: release-please only; add other release bots' labels when a project uses one.
func isReleasePR(pr *PR) bool {
	for _, l := range pr.Labels {
		if strings.HasPrefix(l, "autorelease:") {
			return true
		}
	}
	return false
}

func allRemoved(files []File) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		if f.Status != "removed" {
			return false
		}
	}
	return true
}

// Ref builds the result entry for a PR.
func Ref(pr *PR, category string) ChangeRef {
	ref := ChangeRef{
		Repo: pr.Repo, Number: pr.Number, Title: pr.Title, URL: pr.URL,
		Type: pr.Class.Type, Scope: pr.Class.Scope, Breaking: pr.Class.Breaking, Category: category, TypeRule: pr.Class.Rule,
		Feature: pr.Feature.Target, FeatureRule: pr.Feature.Rule, Release: pr.Release.Target, ReleaseRule: pr.Release.Rule,
		Issues: []int{}, Tests: []string{}, Docs: []string{},
	}
	for _, i := range pr.Issues {
		ref.Issues = append(ref.Issues, i.Number)
	}
	for _, f := range pr.Files {
		switch f.Class {
		case ClassTest:
			ref.TestCount++
			if len(ref.Tests) < maxFilesPerRef {
				ref.Tests = append(ref.Tests, f.Path)
			}
		case ClassDoc:
			ref.DocCount++
			if len(ref.Docs) < maxFilesPerRef {
				ref.Docs = append(ref.Docs, f.Path)
			}
		}
	}
	return ref
}

// Compare groups the PRs of every repo range by feature and category and
// derives the gaps.
func Compare(in CompareInput) Result {
	res := Result{Project: in.Project, From: in.From, To: in.To, Repos: []RepoSummary{}, Features: []FeatureChange{},
		Unclassified: []ChangeRef{}, Gaps: []Gap{}, Rules: ruleHelp}
	byFeature := map[string]*FeatureChange{}
	for _, rr := range in.Repos {
		res.Repos = append(res.Repos, RepoSummary{Repo: rr.Repo, FromTag: rr.FromTag, ToTag: rr.ToTag, PRs: len(rr.PRs), Skipped: rr.Skipped})
		prs := slices.Clone(rr.PRs)
		slices.SortFunc(prs, func(a, b *PR) int { return a.MergedAt.Compare(b.MergedAt) })
		for _, pr := range prs {
			if isReleasePR(pr) {
				continue // the version bump itself, not a change
			}
			cat := Category(pr, in.ShippedBefore)
			ref := Ref(pr, cat)
			res.Summary.Total++
			if cat == CatUnclassified {
				res.Summary.Unclassified++
				res.Unclassified = append(res.Unclassified, ref)
				continue
			}
			fc := byFeature[pr.Feature.Target]
			if fc == nil {
				fc = &FeatureChange{Feature: pr.Feature.Target, New: []ChangeRef{}, Changed: []ChangeRef{}, Fixed: []ChangeRef{}, Removed: []ChangeRef{}, Other: []ChangeRef{}}
				byFeature[pr.Feature.Target] = fc
			}
			fc.Tested = fc.Tested || ref.TestCount > 0
			fc.Documented = fc.Documented || ref.DocCount > 0
			switch cat {
			case CatNew:
				fc.New = append(fc.New, ref)
				res.Summary.New++
			case CatChanged:
				fc.Changed = append(fc.Changed, ref)
				res.Summary.Changed++
			case CatFixed:
				fc.Fixed = append(fc.Fixed, ref)
				res.Summary.Fixed++
			case CatRemoved:
				fc.Removed = append(fc.Removed, ref)
				res.Summary.Removed++
			default:
				fc.Other = append(fc.Other, ref)
				res.Summary.Other++
			}
		}
	}
	for _, fc := range byFeature {
		res.Features = append(res.Features, *fc)
	}
	// Named features alphabetically, the unlinked bucket last.
	slices.SortFunc(res.Features, func(a, b FeatureChange) int {
		switch {
		case a.Feature == "":
			return 1
		case b.Feature == "":
			return -1
		}
		return strings.Compare(a.Feature, b.Feature)
	})
	res.Gaps = findGaps(in, res)
	return res
}
