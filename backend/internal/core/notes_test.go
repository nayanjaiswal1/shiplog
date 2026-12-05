package core

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReleaseNotesDeterministic(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	prs := []*PR{
		{Number: 9, MergedAt: at(1), Title: "feat(billing): invoices <b>", Author: "zoe", Class: Classification{Type: "feat"}, Feature: Link{"billing", RuleScope}},
		{Number: 3, MergedAt: at(1), Title: "feat(auth): passkeys", Author: "Amy", Class: Classification{Type: "feat"}, Feature: Link{"auth", RuleScope}},
		{Number: 2, MergedAt: at(1), Title: "feat(auth): sso", Author: "Amy", Class: Classification{Type: "feat"}, Feature: Link{"auth", RuleScope}},
		{Number: 5, MergedAt: at(2), Title: "fix: crash", Author: "bob", Class: Classification{Type: "fix"}, Issues: []IssueLink{{Number: 12}, {Number: 4}}},
		{Number: 7, MergedAt: at(3), Title: "feat(auth)!: drop v1 tokens", Author: "amy", Class: Classification{Type: "feat", Breaking: true}, Feature: Link{"auth", RuleScope}},
		{Number: 8, MergedAt: at(4), Title: "Tweak things", Author: "bob"},
	}
	render := func(order []*PR) string {
		return ReleaseNotes(Compare(CompareInput{From: "v1.0.0", To: "v1.1.0", ShippedBefore: map[string]bool{},
			Repos: []RepoRange{{Repo: "o/r", FromTag: "v1.0.0", ToTag: "v1.1.0", PRs: order}}}), "o/r", "https://github.com/")
	}
	want := render(prs)
	for range 20 {
		shuffled := slices.Clone(prs)
		rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := render(shuffled); got != want {
			t.Fatalf("output depends on input order:\n%s\n---\n%s", want, got)
		}
	}
	for _, s := range []string{
		"6 merged pull requests since v1.0.0 ([v1.0.0...v1.1.0](https://github.com/o/r/compare/v1.0.0...v1.1.0)).",
		"### Breaking changes and removals\n\n- **auth:** drop v1 tokens ([#7](",
		// Named features alphabetically, conventional prefix dropped, HTML escaped.
		"### New\n\n- **auth:** sso ([#2]()) by @Amy\n- **auth:** passkeys ([#3](", ") by @Amy\n- **billing:** invoices &lt;b&gt; ([#9](",
		"- crash ([#5]()), closes #4, #12 by @bob",
		"### Other\n\n- Tweak things ([#8]()) by @bob",
		"### Contributors\n\n@Amy, @amy, @bob, @zoe\n\n" + NotesMarker + "\n",
	} {
		if !strings.Contains(want, s) {
			t.Errorf("notes lack %q:\n%s", s, want)
		}
	}
}

func TestPreviousVersion(t *testing.T) {
	tags := []string{"v1.0.0", "v1.1.0-rc.1", "v1.1.0-rc.2", "v1.1.0", "v1.2.0-rc.1", "nightly"}
	for tag, want := range map[string]string{
		"v1.0.0":      "",
		"v1.1.0":      "v1.0.0",      // a release covers its release candidates
		"v1.1.0-rc.2": "v1.1.0-rc.1", // a pre-release compares with the tag before it
		"v1.2.0-rc.1": "v1.1.0",
		"v1.2.0":      "v1.1.0",
	} {
		if got := PreviousVersion(tags, tag); got != want {
			t.Errorf("PreviousVersion(%s) = %q, want %q", tag, got, want)
		}
	}
	// No older release: the oldest tag, so every pre-release is included.
	if got := PreviousVersion([]string{"v2.0.0-rc.2", "v2.0.0-rc.1"}, "v2.0.0"); got != "v2.0.0-rc.1" {
		t.Errorf("first release after pre-releases: %q", got)
	}
}
