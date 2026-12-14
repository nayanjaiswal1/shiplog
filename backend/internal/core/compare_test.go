package core

import (
	"testing"
	"time"
)

func TestCompareCategoriesAndGaps(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	prs := []*PR{
		{Repo: "o/api", Number: 1, MergedAt: at(1), Class: Classification{Type: "feat"}, Feature: Link{"billing", RuleScope},
			Files: []File{{Path: "billing.go", Class: ClassCode}}},
		{Repo: "o/api", Number: 2, MergedAt: at(2), Class: Classification{Type: "feat"}, Feature: Link{"auth", RuleScope},
			Files: []File{{Path: "auth_test.go", Class: ClassTest}, {Path: "docs/auth.md", Class: ClassDoc}}},
		{Repo: "o/api", Number: 3, MergedAt: at(3), Class: Classification{Type: "fix"}, Feature: Link{"auth", RuleScope},
			Issues: []IssueLink{{Number: 50, Rule: RuleClosingKeyword}}},
		{Repo: "o/api", Number: 4, MergedAt: at(4), Class: Classification{Type: "refactor", Breaking: true}, Feature: Link{"auth", RuleScope}},
		{Repo: "o/api", Number: 5, MergedAt: at(5), Title: "Restyle"},
		{Repo: "o/api", Number: 6, MergedAt: at(6), Class: Classification{Type: "chore"}},
		{Repo: "o/api", Number: 7, MergedAt: at(7), Class: Classification{Type: "chore", Scope: "master"}, Feature: Link{"master", RuleScope},
			Labels: []string{"autorelease: tagged"}}, // release PR: skipped entirely
	}
	res := Compare(CompareInput{
		From: "v1.0.0", To: "v1.1.0", ShippedBefore: map[string]bool{"auth": true},
		Repos: []RepoRange{
			{Repo: "o/api", FromTag: "v1.0.0", ToTag: "v1.1.0", PRs: prs,
				Runs: []Run{{Name: "CI", Conclusion: "failure", URL: "u"}, {Name: "Lint", Conclusion: "success"}}, OpenIssues: map[int]bool{50: true}},
			{Repo: "o/web", Skipped: "no tag v1.0.0"},
		},
	})
	s := res.Summary
	if s.New != 1 || s.Changed != 1 || s.Fixed != 1 || s.Removed != 1 || s.Other != 1 || s.Unclassified != 1 || s.Total != 6 {
		t.Fatalf("summary %+v", s)
	}
	if len(res.Features) != 3 || res.Features[0].Feature != "auth" || res.Features[1].Feature != "billing" || res.Features[2].Feature != "" {
		t.Fatalf("features %+v", res.Features)
	}
	if res.Features[1].New[0].Number != 1 || res.Features[0].Changed[0].Number != 2 {
		t.Fatalf("billing must be new, auth changed: %+v", res.Features)
	}
	kinds := map[string]int{}
	for _, g := range res.Gaps {
		kinds[g.Kind]++
		if len(g.Evidence) == 0 {
			t.Errorf("gap without evidence: %+v", g)
		}
	}
	want := map[string]int{GapNoTests: 1, GapNoDocs: 1, GapCIFailing: 1, GapIssueOpen: 1, GapUnclassified: 1}
	for k, n := range want {
		if kinds[k] != n {
			t.Errorf("gap %s: got %d want %d (%+v)", k, kinds[k], n, res.Gaps)
		}
	}
}
