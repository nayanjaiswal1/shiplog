// Package manifest loads and validates shiplog.yml: projects, their repos,
// components (path globs inside a repo) and optional classification overrides.
package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Project is one entry under projects:.
type Project struct {
	Slug       string            `json:"slug"`
	Name       string            `json:"name"`
	Repos      []string          `json:"repos"`
	Components map[string]string `json:"components,omitempty"`
	Overrides  Overrides         `json:"overrides"`
}

// Overrides extend the built-in classification defaults.
type Overrides struct {
	Tests    []string          `json:"tests,omitempty"`    // extra test-file globs
	Docs     []string          `json:"docs,omitempty"`     // extra doc-file globs
	Config   []string          `json:"config,omitempty"`   // extra config-file globs
	Features map[string]string `json:"features,omitempty"` // conventional scope -> feature key
}

// Settings is what a project stores besides its name and repos.
type Settings struct {
	Components map[string]string `json:"components,omitempty"`
	Overrides  Overrides         `json:"overrides"`
}

// Settings returns the stored part of p.
func (p Project) Settings() Settings {
	return Settings{Components: p.Components, Overrides: p.Overrides}
}

// MaxProjects and MaxRepos bound one file.
const (
	MaxProjects = 100
	MaxRepos    = 50
)

var (
	slugRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	repoRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	featureRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,62}$`)
)

// ValidSlug reports whether s is a valid project slug.
func ValidSlug(s string) bool { return slugRE.MatchString(s) }

// ValidRepo reports whether s is "owner/name".
func ValidRepo(s string) bool { return repoRE.MatchString(s) && !strings.Contains(s, "..") }

// Error is one problem, located in the file.
type Error struct {
	File string
	Line int
	Key  string
	Msg  string
}

func (e Error) Error() string {
	return fmt.Sprintf("%s:%d: %s: %s", e.File, e.Line, e.Key, e.Msg)
}

type rawFile struct {
	Projects yaml.Node `yaml:"projects"`
}

type rawProject struct {
	Name       string            `yaml:"name"`
	Repos      []string          `yaml:"repos"`
	Components map[string]string `yaml:"components"`
	Overrides  struct {
		Tests    []string          `yaml:"tests"`
		Docs     []string          `yaml:"docs"`
		Config   []string          `yaml:"config"`
		Features map[string]string `yaml:"features"`
	} `yaml:"overrides"`
}

// Parse reads a shiplog.yml body. file names the source in errors. Every
// problem found is returned, joined.
func Parse(file string, r io.Reader) ([]Project, error) {
	data, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%s: read: %w", file, err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, Error{File: file, Line: yamlLine(err), Key: "(file)", Msg: "invalid YAML: " + err.Error()}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var raw rawFile
	if err := dec.Decode(&raw); err != nil {
		return nil, Error{File: file, Line: yamlLine(err), Key: "(file)", Msg: err.Error()}
	}
	if raw.Projects.Kind != yaml.MappingNode || len(raw.Projects.Content) == 0 {
		return nil, Error{File: file, Line: max(raw.Projects.Line, 1), Key: "projects", Msg: "must map at least one project name to its settings"}
	}

	var errs []error
	add := func(line int, key, msg string) {
		errs = append(errs, Error{File: file, Line: line, Key: key, Msg: msg})
	}
	if n := len(raw.Projects.Content) / 2; n > MaxProjects {
		add(raw.Projects.Line, "projects", fmt.Sprintf("at most %d projects per file, got %d", MaxProjects, n))
	}

	var out []Project
	for i := 0; i+1 < len(raw.Projects.Content); i += 2 {
		keyNode, valNode := raw.Projects.Content[i], raw.Projects.Content[i+1]
		slug := keyNode.Value
		key := "projects." + slug
		if !ValidSlug(slug) {
			add(keyNode.Line, key, "project name must be lowercase letters, digits and dashes (max 63)")
			continue
		}
		var rp rawProject
		if err := valNode.Decode(&rp); err != nil {
			add(valNode.Line, key, err.Error())
			continue
		}
		p := Project{Slug: slug, Name: strings.TrimSpace(rp.Name), Components: rp.Components, Overrides: Overrides{
			Tests: rp.Overrides.Tests, Docs: rp.Overrides.Docs, Config: rp.Overrides.Config, Features: rp.Overrides.Features,
		}}
		if p.Name == "" {
			p.Name = slug
		}
		line := func(field string) int { return fieldLine(valNode, field) }
		if len(rp.Repos) == 0 {
			add(valNode.Line, key+".repos", "at least one repo (owner/name) is required")
		}
		if len(rp.Repos) > MaxRepos {
			add(line("repos"), key+".repos", fmt.Sprintf("at most %d repos", MaxRepos))
		}
		seen := map[string]bool{}
		for j, repo := range rp.Repos {
			k := fmt.Sprintf("%s.repos[%d]", key, j)
			switch {
			case !ValidRepo(repo):
				add(line("repos"), k, fmt.Sprintf("invalid repo %q (want owner/name)", repo))
			case seen[strings.ToLower(repo)]:
				add(line("repos"), k, fmt.Sprintf("duplicate repo %q", repo))
			default:
				seen[strings.ToLower(repo)] = true
				p.Repos = append(p.Repos, repo)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(rp.Components)) {
			if err := ValidGlob(rp.Components[name]); err != nil {
				add(line("components"), key+".components."+name, err.Error())
			}
		}
		for field, globs := range map[string][]string{"tests": rp.Overrides.Tests, "docs": rp.Overrides.Docs, "config": rp.Overrides.Config} {
			for j, g := range globs {
				if err := ValidGlob(g); err != nil {
					add(line("overrides"), fmt.Sprintf("%s.overrides.%s[%d]", key, field, j), err.Error())
				}
			}
		}
		for _, scope := range slices.Sorted(maps.Keys(rp.Overrides.Features)) {
			if !featureRE.MatchString(rp.Overrides.Features[scope]) {
				add(line("overrides"), key+".overrides.features."+scope, "feature key must be lowercase letters, digits and . _ / -")
			}
		}
		out = append(out, p)
	}
	if len(errs) > 0 {
		sort.SliceStable(errs, func(a, b int) bool { return errs[a].(Error).Line < errs[b].(Error).Line })
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// ValidGlob checks a path glob: relative, non-empty, no "..".
func ValidGlob(g string) error {
	switch {
	case strings.TrimSpace(g) == "":
		return errors.New("glob must not be empty")
	case strings.HasPrefix(g, "/"):
		return errors.New("glob must be relative to the repo root")
	case strings.Contains(g, ".."):
		return errors.New(`glob must not contain ".."`)
	case len(g) > 200:
		return errors.New("glob too long")
	}
	_, err := globRegexp(g)
	return err
}

func fieldLine(m *yaml.Node, field string) int {
	if m.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == field {
				return m.Content[i].Line
			}
		}
	}
	return m.Line
}

var yamlLineRE = regexp.MustCompile(`line (\d+)`)

func yamlLine(err error) int {
	var n int
	if m := yamlLineRE.FindStringSubmatch(err.Error()); m != nil {
		fmt.Sscan(m[1], &n)
	}
	return max(n, 1)
}
