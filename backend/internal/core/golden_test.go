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

// TestGoldenChangelog checks compare against the CHANGELOG.md release-please
// would write for the made-up repo acme/notes from the same PRs. The fixture
// (testdata/sample.json, testdata/sample-CHANGELOG.md) is hand-written.
//
// Every changelog entry must be in compare with the same type. compare also
// lists PRs the changelog leaves out; each of those must be one of the known,
// explained differences below (logged, not failures):
//   - PRs release-please omits by design: chore, docs, ci, refactor, test,
//     build, style and non-conventional titles (#15, #16, #35); the release
//     PRs themselves (#22, #36) are skipped by compare too;
//   - #37 (feat) is in the v0.2.0..v0.3.0 tag range but missing from the 0.3.0
//     changelog: it merged after release-please had drafted its release PR
//     (#36), so the changelog, not the range, is stale.
func TestGoldenChangelog(t *testing.T) {
	raw, err := os.ReadFile("testdata/sample.json")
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
	byNum := map[int]*PR{}
	for _, pr := range fx.PRs {
		rules.Classify(pr)
		rules.LinkFeature(pr)
		byNum[pr.Number] = pr
	}
	LinkReleases(fx.PRs, fx.Tags)
	// #17 was rebase-merged: its merge SHA is not on the tag, the "(#17)" in the commit message is.
	if r := byNum[17].Release; r.Target != "v0.2.0" || r.Rule != RuleCommitMessage {
		t.Errorf("#17 release = %+v, want v0.2.0 by commit message", r)
	}
	if r := byNum[38].Release; r.Target != "" {
		t.Errorf("#38 merged after the last tag but linked to %q", r.Target)
	}

	entries := parseChangelog(t, "testdata/sample-CHANGELOG.md")
	if len(entries) != 18 { // 7 in 0.3.0, 11 in 0.2.0
		t.Fatalf("changelog parse found %d entries, want 18", len(entries))
	}
	omitted := map[string][]int{
		"v0.2.0": {5, 6, 7, 10, 11, 15, 16, 19, 20},
		"v0.3.0": {25, 28, 29, 32, 33, 35, 37},
	}
	for _, rng := range [][2]string{{"v0.1.0", "v0.2.0"}, {"v0.2.0", "v0.3.0"}} {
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
		known := map[int]bool{}
		for _, n := range omitted[rng[1]] {
			known[n] = true
			if _, ok := got[n]; !ok {
				t.Errorf("%s: #%d (left out of the changelog) missing from compare", rng[1], n)
			}
		}
		for n, ref := range got {
			switch {
			case listed[n]:
			case known[n]:
				t.Logf("%s: #%d %s %q not in changelog", rng[1], n, ref.Type, ref.Title)
			default:
				t.Errorf("%s: #%d %s %q in compare but neither in the changelog nor a known difference", rng[1], n, ref.Type, ref.Title)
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
