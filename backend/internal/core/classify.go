package core

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
)

// Classification and link rules, recorded with each result.
const (
	RuleConventional   = "conventional_title"
	RuleLabel          = "label"
	RuleTitleVerb      = "title_verb"
	RulePaths          = "paths"
	RuleScope          = "scope"
	RuleComponent      = "component"
	RuleClosingKeyword = "closing_keyword"
	RuleMergeSHA       = "merge_sha"
	RuleCommitMessage  = "commit_message"
)

var knownTypes = map[string]bool{
	"feat": true, "fix": true, "refactor": true, "perf": true, "docs": true, "chore": true,
	"test": true, "build": true, "ci": true, "style": true, "revert": true,
}

var labelTypes = map[string]string{
	"bug": "fix", "fix": "fix", "enhancement": "feat", "feature": "feat", "documentation": "docs", "docs": "docs",
	"refactor": "refactor", "performance": "perf", "perf": "perf", "chore": "chore", "dependencies": "chore",
	"ci": "ci", "tests": "test", "test": "test",
}

var verbTypes = map[string]string{
	"fix": "fix", "fixes": "fix", "fixed": "fix", "hotfix": "fix",
	"add": "feat", "adds": "feat", "implement": "feat", "introduce": "feat",
	"refactor": "refactor", "docs": "docs", "document": "docs",
}

var conventionalRE = regexp.MustCompile(`^\s*([A-Za-z]+)(?:\(([^)]*)\))?(!)?:\s*\S`)

// Rules are a project's compiled classification settings.
type Rules struct {
	tests, docs, config []manifest.Glob
	components          []component
	features            map[string]string
}

type component struct {
	name string
	glob manifest.Glob
}

// NewRules compiles project settings on top of the built-in defaults.
func NewRules(s manifest.Settings) *Rules {
	r := &Rules{
		tests:    manifest.CompileGlobs(append(append([]string{}, defaultTestGlobs...), s.Overrides.Tests...)),
		docs:     manifest.CompileGlobs(append(append([]string{}, defaultDocGlobs...), s.Overrides.Docs...)),
		config:   manifest.CompileGlobs(append(append([]string{}, defaultConfigGlobs...), s.Overrides.Config...)),
		features: s.Overrides.Features,
	}
	for _, name := range slices.Sorted(maps.Keys(s.Components)) {
		if g := manifest.CompileGlobs([]string{s.Components[name]}); len(g) == 1 {
			r.components = append(r.components, component{name: name, glob: g[0]})
		}
	}
	return r
}

var (
	defaultTestGlobs = []string{
		"**/*_test.go", "**/*.test.*", "**/*.spec.*", "**/test_*.py", "**/*_test.py",
		"**/__tests__/**", "**/tests/**", "**/test/**", "**/e2e/**", "**/testdata/**", "**/fixtures/**",
	}
	defaultDocGlobs    = []string{"**/*.md", "**/*.mdx", "**/*.rst", "**/docs/**", "**/doc/**", "**/LICENSE*"}
	defaultConfigGlobs = []string{
		".github/**", "**/Dockerfile*", "**/*.yml", "**/*.yaml", "**/*.toml", "**/*.ini", "**/Makefile",
		"**/go.mod", "**/go.sum", "**/package.json", "**/*.lock", "**/package-lock.json", "**/bun.lockb",
		"**/.gitignore", "**/.env.example", "**/tsconfig*.json", "**/Jenkinsfile", "**/*.config.*",
	}
)

// ClassifyFile returns a file's class. Tests win over docs and config, so a
// YAML fixture under testdata/ counts as test.
func (r *Rules) ClassifyFile(path string) string {
	switch {
	case anyMatch(r.tests, path):
		return ClassTest
	case anyMatch(r.docs, path):
		return ClassDoc
	case anyMatch(r.config, path):
		return ClassConfig
	}
	return ClassCode
}

func anyMatch(globs []manifest.Glob, path string) bool {
	for _, g := range globs {
		if g.Match(path) {
			return true
		}
	}
	return false
}

// Classify fills file classes and the PR's type, scope and breaking flag:
// conventional title first, then labels, then the title's leading verb, then
// the file mix. A PR nothing matches keeps Type "" and is reported.
func (r *Rules) Classify(pr *PR) {
	for i := range pr.Files {
		pr.Files[i].Class = r.ClassifyFile(pr.Files[i].Path)
	}
	c := Classification{}
	if m := conventionalRE.FindStringSubmatch(pr.Title); m != nil && knownTypes[strings.ToLower(m[1])] {
		c = Classification{Type: strings.ToLower(m[1]), Scope: normalizeScope(m[2]), Breaking: m[3] == "!", Rule: RuleConventional}
	} else if t := typeFromLabels(pr.Labels); t != "" {
		c = Classification{Type: t, Rule: RuleLabel}
	} else if t := verbTypes[firstWord(pr.Title)]; t != "" {
		c = Classification{Type: t, Rule: RuleTitleVerb}
	} else if t := typeFromFiles(pr.Files); t != "" {
		c = Classification{Type: t, Rule: RulePaths}
	}
	if strings.Contains(pr.Body, "BREAKING CHANGE") || hasLabel(pr.Labels, "breaking", "breaking-change", "breaking change") {
		c.Breaking = true
	}
	pr.Class = c
}

func normalizeScope(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.IndexAny(s, ",/ "); i > 0 && !strings.Contains(s[:i], ".") {
		// "paths,digest" -> "paths": the first scope names the feature
		return s[:i]
	}
	return s
}

func typeFromLabels(labels []string) string {
	for _, l := range labels {
		if t := labelTypes[strings.ToLower(l)]; t != "" {
			return t
		}
	}
	return ""
}

func firstWord(title string) string {
	f := strings.Fields(strings.ToLower(title))
	if len(f) == 0 {
		return ""
	}
	return strings.TrimRight(f[0], ":")
}

func typeFromFiles(files []File) string {
	if len(files) == 0 {
		return ""
	}
	first := files[0].Class
	for _, f := range files[1:] {
		if f.Class != first {
			return ""
		}
	}
	switch first {
	case ClassDoc:
		return "docs"
	case ClassTest:
		return "test"
	case ClassConfig:
		return "chore"
	}
	return ""
}

func hasLabel(labels []string, names ...string) bool {
	for _, l := range labels {
		for _, n := range names {
			if strings.EqualFold(l, n) {
				return true
			}
		}
	}
	return false
}
