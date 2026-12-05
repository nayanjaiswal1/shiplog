package core

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// NotesMarker ends every release body shiplog writes. A release whose body
// carries it was written by shiplog and may be updated; any other release
// is a person's and is left alone unless the project allows overwriting.
const NotesMarker = "<!-- shiplog:release-notes -->"

// MaxNotesBody is GitHub's limit on a release body, in characters.
const MaxNotesBody = 125000

var conventionalPrefixRE = regexp.MustCompile(`^\s*[A-Za-z]+(?:\([^)]*\))?!?:\s*`)

// notesSections lists the release-note sections in order with the compare
// categories each holds.
var notesSections = []struct {
	title string
	cats  []string
}{
	{"Breaking changes and removals", []string{CatRemoved}},
	{"New", []string{CatNew}},
	{"Changed", []string{CatChanged}},
	{"Fixed", []string{CatFixed}},
	{"Other", []string{CatOther, CatUnclassified}},
}

// ReleaseNotes renders the compare of one repo between two tags as
// engineering-style Markdown for a GitHub Release: the PRs by category, each
// with its feature, link, closed issues and author, then the release's gaps
// and contributors. It is deterministic: equal results give equal bytes,
// whatever order the PRs were loaded in. webURL is GitHub's web origin.
func ReleaseNotes(res Result, repo, webURL string) string {
	byCat := map[string][]ChangeRef{}
	for _, fc := range res.Features {
		for _, refs := range [][]ChangeRef{fc.New, fc.Changed, fc.Fixed, fc.Removed, fc.Other} {
			for _, r := range refs {
				byCat[r.Category] = append(byCat[r.Category], r)
			}
		}
	}
	byCat[CatUnclassified] = append(byCat[CatUnclassified], res.Unclassified...)

	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\n", res.To)
	compare := fmt.Sprintf("[%s...%s](%s/%s/compare/%s...%s)", res.From, res.To, strings.TrimRight(webURL, "/"), repo, res.From, res.To)
	if res.Summary.Total == 0 {
		fmt.Fprintf(&b, "No merged pull requests since %s (%s).\n", res.From, compare)
	} else {
		fmt.Fprintf(&b, "%d merged pull request%s since %s (%s).\n", res.Summary.Total, plural(res.Summary.Total), res.From, compare)
	}

	authors := map[string]bool{}
	for _, sec := range notesSections {
		var refs []ChangeRef
		for _, c := range sec.cats {
			refs = append(refs, byCat[c]...)
		}
		if len(refs) == 0 {
			continue
		}
		slices.SortFunc(refs, func(a, b ChangeRef) int {
			// Named features alphabetically, unlinked PRs after them.
			if (a.Feature == "") != (b.Feature == "") {
				if a.Feature == "" {
					return 1
				}
				return -1
			}
			return cmp.Or(strings.Compare(a.Feature, b.Feature), cmp.Compare(a.Number, b.Number))
		})
		fmt.Fprintf(&b, "\n### %s\n\n", sec.title)
		for _, r := range refs {
			b.WriteString("- ")
			if r.Feature != "" {
				fmt.Fprintf(&b, "**%s:** ", escapeMarkdown(r.Feature))
			}
			fmt.Fprintf(&b, "%s ([#%d](%s))", escapeMarkdown(displayTitle(r.Title)), r.Number, r.URL)
			if len(r.Issues) > 0 {
				issues := slices.Sorted(slices.Values(r.Issues))
				parts := make([]string, len(issues))
				for i, n := range issues {
					parts[i] = fmt.Sprintf("#%d", n)
				}
				fmt.Fprintf(&b, ", closes %s", strings.Join(parts, ", "))
			}
			if r.Author != "" {
				fmt.Fprintf(&b, " by @%s", r.Author)
				authors[r.Author] = true
			}
			b.WriteString("\n")
		}
	}

	if len(res.Gaps) > 0 {
		msgs := make([]string, len(res.Gaps))
		for i, g := range res.Gaps {
			msgs[i] = g.Message
		}
		slices.Sort(msgs)
		b.WriteString("\n### Gaps\n\n")
		for _, m := range slices.Compact(msgs) {
			fmt.Fprintf(&b, "- %s\n", escapeMarkdown(m))
		}
	}

	if len(authors) > 0 {
		names := slices.SortedFunc(maps.Keys(authors), func(a, b string) int {
			return cmp.Or(strings.Compare(strings.ToLower(a), strings.ToLower(b)), strings.Compare(a, b))
		})
		for i, n := range names {
			names[i] = "@" + n
		}
		fmt.Fprintf(&b, "\n### Contributors\n\n%s\n", strings.Join(names, ", "))
	}
	b.WriteString("\n" + NotesMarker + "\n")
	return b.String()
}

// WithNotesMarker returns body ending in NotesMarker exactly once.
func WithNotesMarker(body string) string {
	return strings.TrimSpace(strings.ReplaceAll(body, NotesMarker, "")) + "\n\n" + NotesMarker + "\n"
}

// displayTitle drops a conventional-commit prefix ("feat(auth): "); the
// section and feature already say it.
func displayTitle(title string) string {
	if !conventionalRE.MatchString(title) {
		return strings.TrimSpace(title)
	}
	return strings.TrimSpace(conventionalPrefixRE.ReplaceAllString(title, ""))
}

// escapeMarkdown keeps PR text from opening HTML (a title cannot hide the
// rest of the notes in a comment or fake the marker).
func escapeMarkdown(s string) string {
	return strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(s)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
