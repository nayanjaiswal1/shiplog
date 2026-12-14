package core

import (
	"bufio"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
)

// TestGoldenMindForge checks compare against the CHANGELOG.md release-please
// wrote for nayanjaiswal1/lms from the same PRs. Offline: testdata/lms.json
// is a snapshot made by cmd/golden-fixture.
//
// Known, explained differences (logged, not failures):
//   - compare also lists PRs the changelog omits by design (chore, docs, ci,
//     refactor, test and the release PRs themselves) and non-conventional
//     titles release-please skips (#373, #374);
//   - #387 and #391 (feat) are in the v0.3.0..v0.4.0 tag range but missing
//     from the 0.4.0 changelog: they merged after release-please had drafted
//     its release PR (#389), so the changelog, not the range, is stale.
func TestGoldenMindForge(t *testing.T) {
	raw, err := os.ReadFile("testdata/lms.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Repo string     `json:"repo"`
		Tags []TagRange `json:"tags"`
		PRs  []*PR      `json:"prs"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	rules := NewRules(manifest.Settings{})
	for _, pr := range fx.PRs {
		rules.Classify(pr)
		rules.LinkFeature(pr)
	}
	LinkReleases(fx.PRs, fx.Tags)

	entries := parseChangelog(t, "testdata/lms-CHANGELOG.md")
	if len(entries) != 75 { // 3 in 0.4.0, 72 in 0.3.0
		t.Fatalf("changelog parse found only %d entries", len(entries))
	}
	for _, rng := range [][2]string{{"v0.2.0", "v0.3.0"}, {"v0.3.0", "v0.4.0"}} {
		var inRange []*PR
		for _, pr := range fx.PRs {
			if pr.Release.Target == rng[1] {
				inRange = append(inRange, pr)
			}
		}
		res := Compare(CompareInput{From: rng[0], To: rng[1], Repos: []RepoRange{{Repo: fx.Repo, FromTag: rng[0], ToTag: rng[1], PRs: inRange}}})
		got := map[int]ChangeRef{}
		for _, ref := range allRefs(res) {
			got[ref.Number] = ref
		}
		listed := map[int]bool{}
		for _, e := range entries {
			if "v"+e.version != rng[1] {
				continue
			}
			listed[e.pr] = true
			ref, ok := got[e.pr]
			switch {
			case !ok:
				t.Errorf("%s: changelog entry #%d (%s) missing from compare", rng[1], e.pr, e.typ)
			case ref.Type != e.typ:
				t.Errorf("%s: #%d %q: compare type %q, changelog %q", rng[1], e.pr, ref.Title, ref.Type, e.typ)
			}
		}
		for n, ref := range got {
			if !listed[n] {
				t.Logf("%s: #%d %s %q not in changelog", rng[1], n, ref.Type, ref.Title)
			}
		}
	}
}

func allRefs(res Result) []ChangeRef {
	refs := append([]ChangeRef{}, res.Unclassified...)
	for _, f := range res.Features {
		for _, list := range [][]ChangeRef{f.New, f.Changed, f.Fixed, f.Removed, f.Other} {
			refs = append(refs, list...)
		}
	}
	return refs
}

type changelogEntry struct {
	version string
	typ     string
	pr      int
}

var (
	versionRE = regexp.MustCompile(`^## \[(\d+\.\d+\.\d+)\]`)
	entryRE   = regexp.MustCompile(`^\* .*\(\[#(\d+)\]`)
	sections  = map[string]string{"### Features": "feat", "### Bug Fixes": "fix", "### Performance Improvements": "perf"}
)

func parseChangelog(t *testing.T, path string) []changelogEntry {
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []changelogEntry
	var version, typ string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := versionRE.FindStringSubmatch(line); m != nil {
			version, typ = m[1], ""
			continue
		}
		if s, ok := sections[line]; ok {
			typ = s
			continue
		}
		if m := entryRE.FindStringSubmatch(line); m != nil && typ != "" {
			n, _ := strconv.Atoi(m[1])
			out = append(out, changelogEntry{version: version, typ: typ, pr: n})
		}
	}
	return out
}
