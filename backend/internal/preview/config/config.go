// Package config reads a project's .shiplog/preview.yml: the image, the
// install step, the services to run, their data services and environment.
// Keys planned for later milestones are refused with "not supported yet",
// never ignored.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Path of the file inside the repo.
const Path = ".shiplog/preview.yml"

// Limits and defaults of one file.
const (
	maxBody         = 64 << 10 // the API stores at most this much
	maxServices     = 8
	defaultTimeout  = 120 * time.Second
	maxTimeout      = 900 * time.Second
	defaultMemory   = 1024 // MiB
	minMemory       = 128
	maxMemory       = 8192
	maxRunLen       = 8192
	maxImageLen     = 512
	maxDirLen       = 255
	maxReadyPathLen = 1024
	maxPrepareRuns  = 20
	maxPrepareSecr  = 20
	maxPrivateRepos = 10
	maxWatch        = 50
	maxSeedFiles    = 50
)

// pgExtensions may be created in a task's database. The runner creates them
// as a superuser, so the list leaves out every extension that reaches
// outside the database (untrusted languages, dblink, file_fdw, postgres_fdw,
// adminpack).
var pgExtensions = map[string]bool{
	"btree_gin": true, "btree_gist": true, "citext": true, "cube": true, "fuzzystrmatch": true,
	"hstore": true, "intarray": true, "isn": true, "lo": true, "ltree": true,
	"pg_stat_statements": true, "pg_trgm": true, "pgcrypto": true, "seg": true, "tablefunc": true,
	"tcn": true, "tsm_system_rows": true, "tsm_system_time": true, "unaccent": true, "uuid-ossp": true,
}

var (
	// RFC 1035 label: a Kubernetes Service name and a DNS host in the task.
	serviceRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,254}$`)
	randomRE  = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	// ponytail: dir is limited to a safe character set (no spaces or shell
	// metacharacters); widen it when a real repo needs more.
	dirRE = regexp.MustCompile(`^[A-Za-z0-9._@+/-]+$`)
	// Docker reference grammar: [domain[:port]/]path[:tag][@sha256:digest].
	imageRE = regexp.MustCompile(`^` +
		`(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)*(?::[0-9]{1,5})?/)?` +
		`[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*` +
		`(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?` +
		`(?:@sha256:[a-f0-9]{64})?$`)
)

// Keys planned for later milestones.
var (
	notYetTop     = map[string]bool{"checks": true}
	notYetService = map[string]bool{"image": true}
)

type lineErr struct {
	line int
	msg  string
}

type parser struct{ errs []lineErr }

func (p *parser) fail(line int, key, format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	if key != "" {
		msg = key + ": " + msg
	}
	p.errs = append(p.errs, lineErr{max(line, 1), msg})
}

func (p *parser) err() error {
	if len(p.errs) == 0 {
		return nil
	}
	sort.SliceStable(p.errs, func(a, b int) bool { return p.errs[a].line < p.errs[b].line })
	out := make([]error, len(p.errs))
	for i, e := range p.errs {
		out[i] = fmt.Errorf("preview.yml:%d: %s", e.line, e.msg)
	}
	return errors.Join(out...)
}

type field struct {
	name     string
	key, val *yaml.Node
}

// fields lists a mapping's entries, reporting duplicate and non-text keys.
func (p *parser) fields(n *yaml.Node, key string) []field {
	if n.Kind != yaml.MappingNode {
		if key == "" {
			key = "file"
		}
		p.fail(n.Line, key, "must be a mapping of keys to values")
		return nil
	}
	seen := map[string]bool{}
	var out []field
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" {
			p.fail(k.Line, key, "keys must be text")
			continue
		}
		if seen[k.Value] {
			p.fail(k.Line, join(key, k.Value), "duplicate key")
			continue
		}
		seen[k.Value] = true
		out = append(out, field{k.Value, k, v})
	}
	return out
}

func join(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "." + name
}

// text returns a non-null scalar's value.
func (p *parser) text(f field, key string) (string, bool) {
	if f.val.Kind != yaml.ScalarNode || f.val.ShortTag() == "!!null" {
		p.fail(f.val.Line, key, "must be a text value")
		return "", false
	}
	return f.val.Value, true
}

func (p *parser) integer(f field, key string) (int, bool) {
	var n int
	if f.val.Kind != yaml.ScalarNode || f.val.ShortTag() != "!!int" || f.val.Decode(&n) != nil {
		p.fail(f.val.Line, key, "must be a whole number")
		return 0, false
	}
	return n, true
}

func (p *parser) boolean(f field, key string) (bool, bool) {
	var b bool
	if f.val.Kind != yaml.ScalarNode || f.val.ShortTag() != "!!bool" || f.val.Decode(&b) != nil {
		p.fail(f.val.Line, key, "must be true or false")
		return false, false
	}
	return b, true
}

// noAliases refuses anchors and aliases: they are not needed in a file this
// small and make the approved text differ from what runs.
func (p *parser) noAliases(n *yaml.Node) {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		p.fail(n.Line, "", "anchors and aliases are not allowed")
		return
	}
	for _, c := range n.Content {
		p.noAliases(c)
	}
}

// Parse checks the whole file; errors name the line: "preview.yml:12: ...".
// Every problem found is returned, joined, in line order.
func Parse(body []byte) (*Config, error) {
	if len(body) > maxBody {
		return nil, fmt.Errorf("preview.yml:1: file is larger than %d KiB", maxBody>>10)
	}
	dec := yaml.NewDecoder(bytes.NewReader(body))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("preview.yml:1: file is empty")
		}
		return nil, fmt.Errorf("preview.yml:%d: invalid YAML: %s", yamlLine(err), yamlLineRE.ReplaceAllString(strings.TrimPrefix(err.Error(), "yaml: "), ""))
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		line := extra.Line
		if err != nil {
			line = yamlLine(err)
		}
		return nil, fmt.Errorf("preview.yml:%d: only one YAML document is allowed", max(line, 1))
	}
	if len(doc.Content) == 0 {
		return nil, errors.New("preview.yml:1: file is empty")
	}
	root := doc.Content[0]

	p := &parser{}
	p.noAliases(root)
	if err := p.err(); err != nil {
		return nil, err
	}

	c := &Config{}
	var services *field
	var envs []envLine
	for _, f := range p.fields(root, "") {
		switch {
		case f.name == "version":
			if v, ok := p.integer(f, "version"); ok {
				if v != 1 {
					p.fail(f.val.Line, "version", "must be 1, got %d", v)
				}
				c.Version = v
			}
		case f.name == "image":
			if v, ok := p.text(f, "image"); ok {
				if len(v) > maxImageLen || !imageRE.MatchString(v) {
					p.fail(f.val.Line, "image", "%q is not a valid image reference, such as node:22-alpine", v)
				}
				c.Image = v
			}
		case f.name == "services":
			services = &f
		case f.name == "prepare":
			c.Prepare = p.prepare(f)
		case f.name == "data":
			c.Data = p.data(f)
		case f.name == "types":
			c.Types = p.types(f)
		case notYetTop[f.name]:
			p.fail(f.key.Line, "", "%q is not supported yet", f.name)
		default:
			p.fail(f.key.Line, "", "unknown key %q", f.name)
		}
	}
	if root.Kind == yaml.MappingNode {
		if c.Version == 0 && !hasKey(root, "version") {
			p.fail(root.Line, "version", "is required; use version: 1")
		}
		if services == nil {
			p.fail(root.Line, "services", "is required")
		} else {
			c.Services, envs = p.services(*services)
			if c.Data.Redis != nil && services.val.Kind == yaml.MappingNode {
				for i := 0; i+1 < len(services.val.Content); i += 2 {
					if k := services.val.Content[i]; k.Value == "redis" {
						p.fail(k.Line, "services.redis", "the name redis is taken by data.redis; rename this service")
					}
				}
			}
		}
		p.references(c, envs)
		if n := len(c.SecretNames()); n > runnerapi.MaxSecrets {
			p.fail(root.Line, "", "names %d project secrets; at most %d", n, runnerapi.MaxSecrets)
		}
	}
	if err := p.err(); err != nil {
		return nil, err
	}
	return c, nil
}

func hasKey(m *yaml.Node, name string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == name {
			return true
		}
	}
	return false
}

// envLine is one env value and its line, for reference errors.
type envLine struct {
	service, name, value string
	line                 int
}

func (p *parser) services(f field) ([]Service, []envLine) {
	entries := p.fields(f.val, "services")
	if f.val.Kind != yaml.MappingNode {
		return nil, nil
	}
	switch n := len(entries); {
	case n == 0:
		p.fail(f.key.Line, "services", "at least one service is required")
	case n > maxServices:
		p.fail(f.key.Line, "services", "at most %d services, got %d", maxServices, n)
	}
	var out []Service
	var envs []envLine
	public := 0
	for _, e := range entries {
		key := "services." + e.name
		if !serviceRE.MatchString(e.name) {
			p.fail(e.key.Line, key, "service name must be a DNS label: lowercase letters, digits and dashes, starting with a letter (max 63)")
			continue
		}
		s, ev := p.service(e, key)
		if s.Public {
			public++
		}
		envs = append(envs, ev...)
		out = append(out, s)
	}
	if len(entries) > 0 && public != 1 {
		p.fail(f.key.Line, "services", "exactly one service must have public: true, found %d", public)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, envs
}

// references checks every ${...} with its line, so a typo or a value the
// config does not provide is reported before anything runs. Data values
// exist only for the data services the config asks for.
func (p *parser) references(c *Config, envs []envLine) {
	ports := map[string]int{}
	for _, s := range c.Services {
		ports[s.Name] = s.Port
	}
	v := Values{PreviewURL: "x", PreviewHost: "x", Key: make([]byte, 32)}
	if c.Data.Postgres != nil {
		v.Postgres = &PostgresValues{}
	}
	if c.Data.Redis != nil {
		v.Redis = &RedisValues{}
	}
	if c.Data.MinIO != nil {
		v.MinIO = &MinIOValues{}
	}
	for _, ev := range envs {
		if _, err := expand(ev.value, func(ref string) (string, error) {
			// Secret values are entered later; here only the name is checked.
			if name, ok := strings.CutPrefix(ref, "secrets."); ok && runnerapi.ValidSecretName(name) {
				return "", nil
			}
			return resolve(ref, ports, v)
		}); err != nil {
			p.fail(ev.line, "services."+ev.service+".env."+ev.name, "%s", err)
		}
	}
}

// strs reads a list of text values; one becomes a list of one when single.
func (p *parser) strs(f field, key string, single bool) ([]string, bool) {
	if single && f.val.Kind == yaml.ScalarNode {
		v, ok := p.text(f, key)
		return []string{v}, ok
	}
	if f.val.Kind != yaml.SequenceNode {
		p.fail(f.val.Line, key, "must be a list")
		return nil, false
	}
	out := make([]string, 0, len(f.val.Content))
	ok := true
	for _, n := range f.val.Content {
		if n.Kind != yaml.ScalarNode || n.ShortTag() == "!!null" {
			p.fail(n.Line, key, "list items must be text values")
			ok = false
			continue
		}
		out = append(out, n.Value)
	}
	return out, ok
}

// command checks one shell command.
func (p *parser) command(line int, key, v string) bool {
	switch {
	case strings.TrimSpace(v) == "":
		p.fail(line, key, "must not be empty")
	case len(v) > maxRunLen:
		p.fail(line, key, "at most %d characters", maxRunLen)
	case strings.ContainsRune(v, 0):
		p.fail(line, key, "must not contain a NUL character")
	default:
		return true
	}
	return false
}

// paths reads a list of 1..limit clean repo paths (files or folders); the
// repo root itself is refused.
func (p *parser) paths(f field, key string, limit int) []string {
	list, ok := p.strs(f, key, false)
	if !ok {
		return nil
	}
	if len(list) == 0 || len(list) > limit {
		p.fail(f.val.Line, key, "must list 1 to %d paths, got %d", limit, len(list))
		return nil
	}
	for _, v := range list {
		if err := repoPath(v); err != nil {
			p.fail(f.val.Line, key, "%q %s", v, err)
			return nil
		}
	}
	return list
}

// repoPath accepts a clean path inside the repo other than the root.
func repoPath(v string) error {
	if v == "" || v == "." {
		return errors.New("must name a file or folder inside the repo, not the root")
	}
	_, err := cleanDir(v)
	return err
}

func (p *parser) types(f field) Types {
	var out Types
	for _, e := range p.fields(f.val, "types") {
		switch e.name {
		case "ui":
			out.UI = p.paths(e, "types.ui", maxWatch)
		default:
			p.fail(e.key.Line, "", "unknown key %q", "types."+e.name)
		}
	}
	return out
}

func (p *parser) prepare(f field) *Prepare {
	out := &Prepare{}
	hasRun := false
	for _, e := range p.fields(f.val, "prepare") {
		k := "prepare." + e.name
		switch e.name {
		case "run":
			hasRun = true
			list, ok := p.strs(e, k, true)
			if !ok {
				continue
			}
			if len(list) == 0 || len(list) > maxPrepareRuns {
				p.fail(e.val.Line, k, "must hold 1 to %d commands, got %d", maxPrepareRuns, len(list))
				continue
			}
			for _, cmd := range list {
				if !p.command(e.val.Line, k, cmd) {
					list = nil
					break
				}
			}
			out.Run = list
		case "watch":
			out.Watch = p.paths(e, k, maxWatch)
		case "secrets":
			list, ok := p.strs(e, k, false)
			if !ok {
				continue
			}
			if len(list) > maxPrepareSecr {
				p.fail(e.val.Line, k, "at most %d secrets, got %d", maxPrepareSecr, len(list))
				continue
			}
			out.Secrets = p.unique(e.val.Line, k, list, func(n string) string {
				if !runnerapi.ValidSecretName(n) {
					return "is not a valid secret name: A-Z, 0-9 and _, starting with a letter (max 100)"
				}
				return ""
			})
		case "private_repos":
			list, ok := p.strs(e, k, false)
			if !ok {
				continue
			}
			if len(list) > maxPrivateRepos {
				p.fail(e.val.Line, k, "at most %d repos, got %d", maxPrivateRepos, len(list))
				continue
			}
			seen := map[string]bool{}
			out.PrivateRepos = p.unique(e.val.Line, k, list, func(n string) string {
				if !manifest.ValidRepo(n) || strings.HasSuffix(strings.ToLower(n), ".git") {
					return "is not a repo: use owner/name"
				}
				if l := strings.ToLower(n); seen[l] {
					return "is listed twice"
				} else {
					seen[l] = true
				}
				return ""
			})
		default:
			p.fail(e.key.Line, "", "unknown key %q", k)
		}
	}
	if f.val.Kind == yaml.MappingNode && !hasRun {
		p.fail(f.key.Line, "prepare.run", "is required")
	}
	return out
}

// unique checks each name with bad ("" = fine) and refuses repeats; it
// returns the names sorted.
func (p *parser) unique(line int, key string, list []string, bad func(string) string) []string {
	seen := map[string]bool{}
	for _, n := range list {
		if msg := bad(n); msg != "" {
			p.fail(line, key, "%q %s", n, msg)
			return nil
		}
		if seen[n] {
			p.fail(line, key, "%q is listed twice", n)
			return nil
		}
		seen[n] = true
	}
	out := append([]string(nil), list...)
	sort.Strings(out)
	return out
}

func (p *parser) data(f field) Data {
	var d Data
	for _, e := range p.fields(f.val, "data") {
		k := "data." + e.name
		switch e.name {
		case "postgres":
			d.Postgres = p.postgres(e, k)
		case "redis":
			d.Redis = &Redis{Version: 7}
			for _, g := range p.fields(e.val, k) {
				gk := k + "." + g.name
				switch g.name {
				case "version":
					if v, ok := p.integer(g, gk); ok {
						if v != 6 && v != 7 {
							p.fail(g.val.Line, gk, "must be 6 or 7, got %d", v)
						}
						d.Redis.Version = v
					}
				case "prefix_env":
					p.fail(g.key.Line, "", "%q is not supported yet", gk)
				default:
					p.fail(g.key.Line, "", "unknown key %q", gk)
				}
			}
		case "minio":
			d.MinIO = &MinIO{}
			for _, g := range p.fields(e.val, k) {
				gk := k + "." + g.name
				if g.name != "seed" {
					p.fail(g.key.Line, "", "unknown key %q", gk)
					continue
				}
				if v, ok := p.text(g, gk); ok {
					if err := repoPath(v); err != nil {
						p.fail(g.val.Line, gk, "%s", err)
					} else {
						d.MinIO.Seed = v
					}
				}
			}
		default:
			p.fail(e.key.Line, "", "unknown key %q", k)
		}
	}
	return d
}

func (p *parser) postgres(f field, key string) *Postgres {
	out := &Postgres{}
	hasVersion := false
	for _, g := range p.fields(f.val, key) {
		k := key + "." + g.name
		switch g.name {
		case "version":
			hasVersion = true
			if v, ok := p.integer(g, k); ok {
				if v < 13 || v > 18 {
					p.fail(g.val.Line, k, "must be between 13 and 18, got %d", v)
				}
				out.Version = v
			}
		case "extensions":
			if list, ok := p.strs(g, k, false); ok {
				out.Extensions = p.unique(g.val.Line, k, list, func(n string) string {
					if !pgExtensions[n] {
						return "is not an allowed extension; allowed: " + strings.Join(sortedKeys(pgExtensions), ", ")
					}
					return ""
				})
			}
		case "migrate":
			if v, ok := p.text(g, k); ok && p.command(g.val.Line, k, v) {
				out.Migrate = v
			}
		case "seed":
			if g.val.Kind == yaml.ScalarNode {
				if v, ok := p.text(g, k); ok && p.command(g.val.Line, k, v) {
					out.SeedRun = v
				}
				continue
			}
			files := p.paths(g, k, maxSeedFiles)
			for _, s := range files {
				if !strings.HasSuffix(s, ".sql") {
					p.fail(g.val.Line, k, "%q must be a .sql file; use one string for a seed command", s)
					files = nil
					break
				}
			}
			out.SeedFiles = files
		case "watch":
			out.Watch = p.paths(g, k, maxWatch)
		case "settings":
			p.fail(g.key.Line, "", "%q is not supported yet", k)
		default:
			p.fail(g.key.Line, "", "unknown key %q", k)
		}
	}
	if f.val.Kind == yaml.MappingNode && !hasVersion {
		p.fail(f.key.Line, key+".version", "is required, such as 17")
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (p *parser) service(e field, key string) (Service, []envLine) {
	s := Service{Name: e.name, ReadyTimeout: defaultTimeout, MemoryMiB: defaultMemory, Env: map[string]string{}}
	var envs []envLine
	var hasRun, hasPort bool
	for _, f := range p.fields(e.val, key) {
		k := key + "." + f.name
		switch f.name {
		case "dir":
			if v, ok := p.text(f, k); ok {
				if d, err := cleanDir(v); err != nil {
					p.fail(f.val.Line, k, "%s", err)
				} else {
					s.Dir = d
				}
			}
		case "run":
			hasRun = true
			if v, ok := p.text(f, k); ok && p.command(f.val.Line, k, v) {
				s.Run = v
			}
		case "port":
			hasPort = true
			if v, ok := p.integer(f, k); ok {
				if v < 1 || v > 65535 {
					p.fail(f.val.Line, k, "must be between 1 and 65535, got %d", v)
				}
				s.Port = v
			}
		case "public":
			if v, ok := p.boolean(f, k); ok {
				s.Public = v
			}
		case "ready":
			if v, ok := p.text(f, k); ok {
				if !validReadyPath(v) {
					p.fail(f.val.Line, k, "must be an HTTP path starting with \"/\", without spaces")
				}
				s.Ready = v
			}
		case "ready_timeout":
			if v, ok := p.text(f, k); ok {
				d, err := time.ParseDuration(v)
				switch {
				case err != nil:
					p.fail(f.val.Line, k, "must be a duration such as 300s, got %q", v)
				case d < time.Second || d > maxTimeout:
					p.fail(f.val.Line, k, "must be between 1s and %s, got %s", maxTimeout, v)
				default:
					s.ReadyTimeout = d
				}
			}
		case "memory":
			if v, ok := p.integer(f, k); ok {
				if v < minMemory || v > maxMemory {
					p.fail(f.val.Line, k, "must be between %d and %d MiB, got %d", minMemory, maxMemory, v)
				}
				s.MemoryMiB = v
			}
		case "env":
			for _, ef := range p.fields(f.val, k) {
				ek := k + "." + ef.name
				if !envNameRE.MatchString(ef.name) {
					p.fail(ef.key.Line, ek, "not a valid environment variable name")
					continue
				}
				if ef.val.Kind != yaml.ScalarNode || ef.val.ShortTag() == "!!null" {
					p.fail(ef.val.Line, ek, "must be a value; use \"\" for an empty one")
					continue
				}
				s.Env[ef.name] = ef.val.Value
				envs = append(envs, envLine{e.name, ef.name, ef.val.Value, ef.val.Line})
			}
		default:
			if notYetService[f.name] {
				p.fail(f.key.Line, "", "%q is not supported yet", k)
			} else {
				p.fail(f.key.Line, "", "unknown key %q", k)
			}
		}
	}
	if e.val.Kind == yaml.MappingNode {
		if !hasRun {
			p.fail(e.key.Line, key+".run", "is required")
		}
		if !hasPort {
			p.fail(e.key.Line, key+".port", "is required")
		}
	}
	return s, envs
}

// cleanDir accepts a clean relative path inside the repo; "." is the root.
func cleanDir(d string) (string, error) {
	switch {
	case d == "" || d == ".":
		return "", nil
	case len(d) > maxDirLen:
		return "", fmt.Errorf("at most %d characters", maxDirLen)
	case strings.Contains(d, `\`):
		return "", errors.New(`must use "/" between folders, not "\"`)
	case strings.HasPrefix(d, "/"):
		return "", errors.New("must be relative to the repo root")
	case !dirRE.MatchString(d):
		return "", errors.New("may hold only letters, digits and . _ @ + - /")
	case path.Clean(d) != d:
		return "", fmt.Errorf("must be a clean path, such as %q", path.Clean(d))
	}
	for _, part := range strings.Split(d, "/") {
		if part == ".." {
			return "", errors.New(`must not contain ".."`)
		}
	}
	return d, nil
}

func validReadyPath(s string) bool {
	if !strings.HasPrefix(s, "/") || len(s) > maxReadyPathLen {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// Env returns each service's final environment (service name → env), every
// ${...} filled in. Every service has an entry, empty when it sets nothing.
func (c *Config) Env(v Values) (map[string]map[string]string, error) {
	ports := make(map[string]int, len(c.Services))
	for _, s := range c.Services {
		ports[s.Name] = s.Port
	}
	out := make(map[string]map[string]string, len(c.Services))
	for _, s := range c.Services {
		env := make(map[string]string, len(s.Env))
		for name, raw := range s.Env {
			val, err := expand(raw, func(ref string) (string, error) { return resolve(ref, ports, v) })
			if err != nil {
				return nil, fmt.Errorf("service %s: env %s: %w", s.Name, name, err)
			}
			env[name] = val
		}
		out[s.Name] = env
	}
	return out, nil
}

// resolve returns the value of one reference, the text between "${" and "}".
func resolve(ref string, ports map[string]int, v Values) (string, error) {
	switch ref {
	case "preview.url":
		if v.PreviewURL == "" {
			return "", errors.New("${preview.url} has no value")
		}
		return v.PreviewURL, nil
	case "preview.host":
		if v.PreviewHost == "" {
			return "", errors.New("${preview.host} has no value")
		}
		return v.PreviewHost, nil
	}
	if rest, ok := strings.CutPrefix(ref, "services."); ok {
		if name, ok := strings.CutSuffix(rest, ".url"); ok {
			port, found := ports[name]
			if !found {
				return "", fmt.Errorf("${%s}: no service named %q", ref, name)
			}
			if u, ok := v.ServiceURLs[name]; ok {
				return u, nil
			}
			return fmt.Sprintf("http://%s:%d", name, port), nil
		}
	}
	if field, ok := strings.CutPrefix(ref, "postgres."); ok {
		if pg, known := postgresValue(field, v.Postgres); known {
			if v.Postgres == nil {
				return "", fmt.Errorf("${%s} has no value: it needs data.postgres", ref)
			}
			return pg, nil
		}
	}
	if field, ok := strings.CutPrefix(ref, "redis."); ok {
		if rd, known := redisValue(field, v.Redis); known {
			if v.Redis == nil {
				return "", fmt.Errorf("${%s} has no value: it needs data.redis", ref)
			}
			return rd, nil
		}
	}
	if field, ok := strings.CutPrefix(ref, "minio."); ok {
		if mn, known := minioValue(field, v.MinIO); known {
			if v.MinIO == nil {
				return "", fmt.Errorf("${%s} has no value: it needs data.minio", ref)
			}
			return mn, nil
		}
	}
	if name, ok := strings.CutPrefix(ref, "secrets."); ok {
		if !runnerapi.ValidSecretName(name) {
			return "", fmt.Errorf("${%s}: secret names are A-Z, 0-9 and _, starting with a letter (max 100)", ref)
		}
		val, found := v.Secrets[name]
		if !found {
			return "", fmt.Errorf("${%s}: the project has no secret %s", ref, name)
		}
		return val, nil
	}
	if name, ok := strings.CutPrefix(ref, "random."); ok {
		if !randomRE.MatchString(name) {
			return "", fmt.Errorf("${%s}: random names are 1 to 40 of a-z, 0-9 and _", ref)
		}
		if len(v.Key) < 32 {
			return "", fmt.Errorf("${%s}: the task has no preview key", ref)
		}
		return runnerapi.Derive(v.Key, "random."+name), nil
	}
	return "", fmt.Errorf("unknown value ${%s}; use preview.url, preview.host, services.<name>.url, random.<name>, "+
		"postgres.url, postgres.host, postgres.port, postgres.user, postgres.password, postgres.database, "+
		"redis.url, redis.host, redis.port, minio.endpoint, minio.url, minio.bucket, minio.access_key, minio.secret_key "+
		"or secrets.<NAME>", ref)
}

// postgresValue returns ${postgres.<field>}; known is false for an unknown
// field. p may be nil (the value is then "").
func postgresValue(field string, p *PostgresValues) (val string, known bool) {
	var x PostgresValues
	if p != nil {
		x = *p
	}
	switch field {
	case "url":
		return x.URL(), true
	case "host":
		return x.Host, true
	case "port":
		return strconv.Itoa(x.Port), true
	case "user":
		return x.User, true
	case "password":
		return x.Password, true
	case "database":
		return x.Database, true
	}
	return "", false
}

// redisValue returns ${redis.<field>}, as postgresValue.
func redisValue(field string, r *RedisValues) (val string, known bool) {
	var x RedisValues
	if r != nil {
		x = *r
	}
	switch field {
	case "url":
		return x.URL(), true
	case "host":
		return x.Host, true
	case "port":
		return strconv.Itoa(x.Port), true
	}
	return "", false
}

// minioValue returns ${minio.<field>}, as postgresValue.
func minioValue(field string, m *MinIOValues) (val string, known bool) {
	var x MinIOValues
	if m != nil {
		x = *m
	}
	switch field {
	case "endpoint":
		return x.Endpoint, true
	case "url":
		return x.URL(), true
	case "bucket":
		return x.Bucket, true
	case "access_key":
		return x.AccessKey, true
	case "secret_key":
		return x.SecretKey, true
	}
	return "", false
}

// expand fills every "${ref}" in s; "$${" writes a literal "${".
func expand(s string, lookup func(ref string) (string, error)) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], "$${"):
			b.WriteString("${")
			i += 3
		case strings.HasPrefix(s[i:], "${"):
			end := strings.IndexByte(s[i+2:], '}')
			if end < 0 {
				return "", fmt.Errorf("unterminated ${ in %q", s)
			}
			val, err := lookup(s[i+2 : i+2+end])
			if err != nil {
				return "", err
			}
			b.WriteString(val)
			i += 2 + end + 1
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String(), nil
}

var yamlLineRE = regexp.MustCompile(`line (\d+): `)

func yamlLine(err error) int {
	var n int
	if m := yamlLineRE.FindStringSubmatch(err.Error()); m != nil {
		fmt.Sscan(m[1], &n)
	}
	return max(n, 1)
}
