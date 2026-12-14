package core

import (
	"fmt"
	"strconv"
)

// Gap kinds.
const (
	GapNoTests      = "feature_without_tests"
	GapNoDocs       = "feature_without_docs"
	GapCIFailing    = "ci_failing_at_tag"
	GapIssueOpen    = "issue_open_after_fix"
	GapUnclassified = "pr_without_type"
)

// Evidence points at the fact behind a gap.
type Evidence struct {
	Kind string `json:"kind"` // pr, run or issue
	Ref  string `json:"ref"`
	URL  string `json:"url"`
}

// Gap is something a release is missing.
type Gap struct {
	Kind     string     `json:"kind"`
	Message  string     `json:"message"`
	Feature  string     `json:"feature,omitempty"`
	Repo     string     `json:"repo,omitempty"`
	Evidence []Evidence `json:"evidence"`
}

var failedConclusions = map[string]bool{"failure": true, "timed_out": true, "startup_failure": true}

func prEvidence(r ChangeRef) Evidence {
	return Evidence{Kind: "pr", Ref: r.Repo + "#" + strconv.Itoa(r.Number), URL: r.URL}
}

func findGaps(in CompareInput, res Result) []Gap {
	gaps := []Gap{}
	for _, fc := range res.Features {
		shipped := append(append([]ChangeRef{}, fc.New...), fc.Changed...)
		var feats []Evidence
		for _, r := range shipped {
			if r.Type == "feat" {
				feats = append(feats, prEvidence(r))
			}
		}
		if len(feats) == 0 || fc.Feature == "" {
			continue
		}
		if !fc.Tested {
			gaps = append(gaps, Gap{Kind: GapNoTests, Feature: fc.Feature, Evidence: feats,
				Message: fmt.Sprintf("Feature %q shipped %d feat PR(s) and none of its PRs in this range changed a test file.", fc.Feature, len(feats))})
		}
		if !fc.Documented {
			gaps = append(gaps, Gap{Kind: GapNoDocs, Feature: fc.Feature, Evidence: feats,
				Message: fmt.Sprintf("Feature %q shipped %d feat PR(s) and none of its PRs in this range changed a doc file.", fc.Feature, len(feats))})
		}
	}
	for _, rr := range in.Repos {
		var failed []Evidence
		for _, run := range rr.Runs {
			if failedConclusions[run.Conclusion] {
				failed = append(failed, Evidence{Kind: "run", Ref: run.Name, URL: run.URL})
			}
		}
		if len(failed) > 0 {
			gaps = append(gaps, Gap{Kind: GapCIFailing, Repo: rr.Repo, Evidence: failed,
				Message: fmt.Sprintf("%d CI run(s) failed on %s at %s.", len(failed), rr.Repo, rr.ToTag)})
		}
		for _, pr := range rr.PRs {
			for _, is := range pr.Issues {
				if rr.OpenIssues[is.Number] {
					ref := rr.Repo + "#" + strconv.Itoa(is.Number)
					gaps = append(gaps, Gap{Kind: GapIssueOpen, Repo: rr.Repo,
						Message: fmt.Sprintf("Issue %s is open although #%d, which fixes it, shipped in this range.", ref, pr.Number),
						Evidence: []Evidence{
							{Kind: "issue", Ref: ref, URL: "https://github.com/" + rr.Repo + "/issues/" + strconv.Itoa(is.Number)},
							prEvidence(Ref(pr, "")),
						}})
				}
			}
		}
	}
	for _, r := range res.Unclassified {
		gaps = append(gaps, Gap{Kind: GapUnclassified, Repo: r.Repo, Evidence: []Evidence{prEvidence(r)},
			Message: fmt.Sprintf("%s#%d has no change type: no conventional title, type label or recognisable files.", r.Repo, r.Number)})
	}
	return gaps
}
