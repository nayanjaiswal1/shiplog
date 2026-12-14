package manifest

import (
	"strings"
	"testing"
)

func TestParseValid(t *testing.T) {
	ps, err := Parse("shiplog.yml", strings.NewReader(`
projects:
  mindforge:
    repos: [nayanjaiswal1/lms]
    components: { backend: "backend/**", frontend: "frontend/**" }
    overrides:
      tests: ["e2e/**"]
      features: { accounts: auth }
  other:
    name: Other Product
    repos: [org/api, org/web]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].Slug != "mindforge" || ps[0].Name != "mindforge" || ps[1].Name != "Other Product" {
		t.Fatalf("unexpected %+v", ps)
	}
	if ps[0].Components["backend"] != "backend/**" || ps[0].Overrides.Features["accounts"] != "auth" || len(ps[1].Repos) != 2 {
		t.Fatalf("unexpected %+v", ps)
	}
}

func TestParseReportsEveryProblemWithLocation(t *testing.T) {
	_, err := Parse("shiplog.yml", strings.NewReader(`projects:
  Bad_Name:
    repos: [a/b]
  ok:
    repos: [not-a-repo, a/b, A/B]
    components: { api: "/abs/**" }
`))
	if err == nil {
		t.Fatal("expected errors")
	}
	msg := err.Error()
	for _, want := range []string{
		"shiplog.yml:2: projects.Bad_Name: project name",
		`shiplog.yml:5: projects.ok.repos[0]: invalid repo "not-a-repo"`,
		`projects.ok.repos[2]: duplicate repo "A/B"`,
		"shiplog.yml:6: projects.ok.components.api: glob must be relative",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in:\n%s", want, msg)
		}
	}
}

func TestParseRejectsUnknownKeysAndEmpty(t *testing.T) {
	if _, err := Parse("f", strings.NewReader("projects:\n  a:\n    repo: [x/y]\n")); err == nil || !strings.Contains(err.Error(), "repo") {
		t.Fatalf("unknown key must fail: %v", err)
	}
	if _, err := Parse("f", strings.NewReader("projects: {}\n")); err == nil {
		t.Fatal("empty projects must fail")
	}
}

func TestGlob(t *testing.T) {
	cases := []struct {
		glob, path string
		want       bool
	}{
		{"backend/**", "backend/internal/x.go", true},
		{"backend/**", "frontend/x.ts", false},
		{"**/*_test.go", "x_test.go", true},
		{"**/*_test.go", "a/b/x_test.go", true},
		{"docs/*.md", "docs/a/b.md", false},
		{"*.md", "README.md", true},
	}
	for _, c := range cases {
		g := CompileGlobs([]string{c.glob})[0]
		if g.Match(c.path) != c.want {
			t.Errorf("%s ~ %s: want %v", c.glob, c.path, c.want)
		}
	}
}
