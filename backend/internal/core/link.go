package core

import (
	"regexp"
	"strconv"
	"strings"
)

// LinkFeature sets the PR's feature: a "feature:<key>" label, else the
// conventional scope (mapped through overrides.features), else the component
// most of its code files fall in.
func (r *Rules) LinkFeature(pr *PR) {
	for _, l := range pr.Labels {
		if key, ok := cutAnyPrefix(strings.ToLower(l), "feature:", "feature/"); ok && strings.TrimSpace(key) != "" {
			pr.Feature = Link{Target: strings.TrimSpace(key), Rule: RuleLabel}
			return
		}
	}
	if s := pr.Class.Scope; s != "" {
		if mapped, ok := r.features[s]; ok {
			s = mapped
		}
		pr.Feature = Link{Target: s, Rule: RuleScope}
		return
	}
	if len(r.components) == 0 {
		pr.Feature = Link{}
		return
	}
	counts := map[string]int{}
	best := ""
	for _, f := range pr.Files {
		if f.Class != ClassCode {
			continue
		}
		for _, c := range r.components {
			if c.glob.Match(f.Path) {
				counts[c.name]++
				if counts[c.name] > counts[best] || (counts[c.name] == counts[best] && c.name < best) {
					best = c.name
				}
				break
			}
		}
	}
	if best == "" {
		pr.Feature = Link{}
		return
	}
	pr.Feature = Link{Target: best, Rule: RuleComponent}
}

func cutAnyPrefix(s string, prefixes ...string) (string, bool) {
	for _, p := range prefixes {
		if rest, ok := strings.CutPrefix(s, p); ok {
			return rest, true
		}
	}
	return "", false
}

// closingRE matches GitHub's closing keywords: "fixes #12", "Closes owner/repo#12".
var closingRE = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\s*:?\s+(?:([\w.-]+/[\w.-]+))?#(\d+)\b`)

// LinkIssues records the issues the PR closes in its own repo.
func LinkIssues(pr *PR) {
	seen := map[int]bool{}
	pr.Issues = nil
	for _, m := range closingRE.FindAllStringSubmatch(pr.Body, -1) {
		if m[1] != "" && !strings.EqualFold(m[1], pr.Repo) {
			continue
		}
		n, err := strconv.Atoi(m[2])
		if err != nil || n == pr.Number || seen[n] {
			continue
		}
		seen[n] = true
		pr.Issues = append(pr.Issues, IssueLink{Number: n, Rule: RuleClosingKeyword})
	}
}

var (
	squashRefRE = regexp.MustCompile(`\(#(\d+)\)\s*$`)
	mergeRefRE  = regexp.MustCompile(`^Merge pull request #(\d+)`)
)

// LinkReleases assigns each PR to the first tag (ascending semver) whose range
// contains it: by merge commit SHA, else by the PR number in a commit's first
// line (squash "(#12)" or "Merge pull request #12"). Keying on the PR number
// works for squash, rebase and merge commits alike.
func LinkReleases(prs []*PR, tags []TagRange) {
	bySHA := make(map[string]*PR, len(prs))
	byNum := make(map[int]*PR, len(prs))
	for _, pr := range prs {
		pr.Release = Link{}
		if pr.MergeSHA != "" {
			bySHA[pr.MergeSHA] = pr
		}
		byNum[pr.Number] = pr
	}
	for _, t := range SortTags(tags) {
		for _, c := range t.Commits {
			if pr, ok := bySHA[c.SHA]; ok && pr.Release.Target == "" {
				pr.Release = Link{Target: t.Name, Rule: RuleMergeSHA}
				continue
			}
			if n := commitPRNumber(c.Message); n > 0 {
				if pr, ok := byNum[n]; ok && pr.Release.Target == "" {
					pr.Release = Link{Target: t.Name, Rule: RuleCommitMessage}
				}
			}
		}
	}
}

func commitPRNumber(message string) int {
	first, _, _ := strings.Cut(message, "\n")
	first = strings.TrimSpace(first)
	for _, re := range []*regexp.Regexp{squashRefRE, mergeRefRE} {
		if m := re.FindStringSubmatch(first); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
	}
	return 0
}
