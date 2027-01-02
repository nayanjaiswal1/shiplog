// Package plan decides, without side effects, a task's final settings
// (built-in defaults, then each layer, design §6) and what data it gets
// (shared or new, by fixed rules with reasons, spec §9). The API runs it to
// save a task and to answer POST /api/tasks/resolve; the runner runs the
// same code on the config it found, so both always agree.
//
// Contract: openspec/changes/m3/contracts.md. Change it there first.
package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Sources: where a final setting came from.
const (
	SourceBuiltIn  = "built_in"
	SourceProject  = "project"  // the project's default template (milestone 4)
	SourceTemplate = "template" // the template chosen for the task (milestone 4)
	SourceTask     = "task"     // what the user set on the task
	SourceCeiling  = "ceiling"  // cut to the instance's ceiling
	SourceAgent    = "agent"    // the agent changed a backend file (UI only → full stack)
)

// Bounds of settings.
const (
	MinMemoryMiB = 256
	MinDiskMiB   = 1024
	MaxEnv       = 50
	MaxEnvValue  = 4096 // bytes
	// MaxEnvBytes caps the JSON of all env values together, so the merged
	// settings fit the tasks.settings column (64 KiB, migration 013).
	MaxEnvBytes = 32 << 10

	// Milestone 4. Rules and the prompt texts together stay well inside
	// the 64 KiB tasks.settings and task_templates.settings checks.
	MaxRules      = 20
	MaxRule       = 2000    // bytes of one rule
	MaxRulesBytes = 8 << 10 // bytes of all final rules together
	MaxPromptText = 4 << 10 // bytes of prompt_before and of prompt_after
	MaxLabels     = 10
)

// Agents are the coding agents a task may use; the first is the built-in
// default.
var Agents = []string{"claude", "codex"}

// ModelRE is a valid model name ("" = the CLI's default); the same rule as
// tasks.agent_model.
var ModelRE = regexp.MustCompile(`^[A-Za-z0-9._\[\]-]{0,100}$`)

// LabelRE is a valid runner label.
var LabelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// Instance holds the install's defaults and ceilings (API environment).
type Instance struct {
	MemoryMiB, MaxMemoryMiB int // default and ceiling of Settings.MemoryMiB
	DiskMiB, MaxDiskMiB     int // default and ceiling of Settings.DiskMiB
	IdleMinutes             int // default of Settings.IdleMinutes (milestone 6)
}

// Check reports an Instance whose defaults are out of their bounds.
func (in Instance) Check() error {
	if in.MemoryMiB < MinMemoryMiB || in.MaxMemoryMiB < in.MemoryMiB {
		return fmt.Errorf("plan: task memory default %d MiB must be at least %d and at most the ceiling %d", in.MemoryMiB, MinMemoryMiB, in.MaxMemoryMiB)
	}
	if in.DiskMiB < MinDiskMiB || in.MaxDiskMiB < in.DiskMiB {
		return fmt.Errorf("plan: task disk default %d MiB must be at least %d and at most the ceiling %d", in.DiskMiB, MinDiskMiB, in.MaxDiskMiB)
	}
	if in.IdleMinutes < runnerapi.MinIdleMinutes || in.IdleMinutes > runnerapi.MaxIdleMinutes {
		return fmt.Errorf("plan: task idle time %d minutes must be %d to %d", in.IdleMinutes, runnerapi.MinIdleMinutes, runnerapi.MaxIdleMinutes)
	}
	return nil
}

// Partial is one layer's settings; a nil field means "no opinion". Its JSON
// is the "settings" object of the API.
type Partial struct {
	Type      *string           `json:"type,omitempty"`
	Data      *PartialData      `json:"data,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	MemoryMiB *int              `json:"memory_mib,omitempty"`
	DiskMiB   *int              `json:"disk_mib,omitempty"`

	// Milestone 4. Rules are added to the earlier layers' rules; Labels
	// replace them (a pointer, so [] clears).
	Agent        *string   `json:"agent,omitempty"`
	Model        *string   `json:"model,omitempty"`
	Rules        []string  `json:"rules,omitempty"`
	PromptBefore *string   `json:"prompt_before,omitempty"`
	PromptAfter  *string   `json:"prompt_after,omitempty"`
	Labels       *[]string `json:"labels,omitempty"`

	// Milestone 6. IdleMinutes replaces the earlier layers' value.
	IdleMinutes *int `json:"idle_minutes,omitempty"`
}

// PartialData are a layer's data choices.
type PartialData struct {
	Postgres *string `json:"postgres,omitempty"`
	Redis    *string `json:"redis,omitempty"`
	MinIO    *string `json:"minio,omitempty"`
}

// Layer is a Partial and its source (SourceProject, SourceTemplate or
// SourceTask).
type Layer struct {
	Source  string
	Partial Partial
}

// FieldError is a setting that cannot be used. Field is its path from the
// request's top, such as "settings.data.postgres"; the API answers 422 with
// it, the runner fails the task with Message.
type FieldError struct {
	Field, Message string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Message }

func fieldErr(field, format string, a ...any) error {
	return &FieldError{Field: field, Message: fmt.Sprintf(format, a...)}
}

// ParseLayer reads a "settings" JSON object; unknown fields are errors.
// Empty input or null is no opinion at all.
func ParseLayer(raw []byte) (Partial, error) {
	var p Partial
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return p, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fieldErr("settings", "%s", strings.TrimPrefix(err.Error(), "json: "))
	}
	if dec.More() {
		return p, fieldErr("settings", "must be one JSON object")
	}
	return p, nil
}

// Sources maps each final field to its source: "type", "data.postgres",
// "data.redis", "data.minio", "memory_mib", "disk_mib", "env.<NAME>",
// "agent", "model", "prompt_before", "prompt_after", "labels",
// "idle_minutes" and "rules.<index>" (index into the final Rules).
type Sources map[string]string

// BuiltIn is the settings every task starts from.
func BuiltIn(in Instance) runnerapi.Settings {
	return runnerapi.Settings{
		Type: runnerapi.TypeFull,
		Data: runnerapi.DataSettings{Postgres: runnerapi.DataAuto, Redis: runnerapi.DataAuto, MinIO: runnerapi.DataAuto},
		Env:  map[string]string{}, MemoryMiB: in.MemoryMiB, DiskMiB: in.DiskMiB,
		Agent: Agents[0], Rules: []string{}, Labels: []string{}, IdleMinutes: in.IdleMinutes,
	}
}

var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

// Merge applies layers in order over BuiltIn: env merges by name (later
// wins), every other field is replaced; memory and disk are then cut to the
// instance's ceiling. It checks every value a layer sets.
func Merge(in Instance, layers ...Layer) (runnerapi.Settings, Sources, error) {
	s := BuiltIn(in)
	src := Sources{"type": SourceBuiltIn, "data.postgres": SourceBuiltIn, "data.redis": SourceBuiltIn,
		"data.minio": SourceBuiltIn, "memory_mib": SourceBuiltIn, "disk_mib": SourceBuiltIn,
		"agent": SourceBuiltIn, "model": SourceBuiltIn, "prompt_before": SourceBuiltIn, "prompt_after": SourceBuiltIn, "labels": SourceBuiltIn,
		"idle_minutes": SourceBuiltIn}
	for _, l := range layers {
		p := l.Partial
		if p.Type != nil {
			if *p.Type != runnerapi.TypeFull && *p.Type != runnerapi.TypeUI {
				return s, nil, fieldErr("settings.type", "must be %q or %q", runnerapi.TypeFull, runnerapi.TypeUI)
			}
			s.Type, src["type"] = *p.Type, l.Source
		}
		if d := p.Data; d != nil {
			sets := []struct {
				name  string
				v     *string
				dst   *string
				allow []string
			}{
				{"postgres", d.Postgres, &s.Data.Postgres, []string{runnerapi.DataAuto, runnerapi.DataShared, runnerapi.DataContainer}},
				{"redis", d.Redis, &s.Data.Redis, []string{runnerapi.DataAuto, runnerapi.DataContainer}},
				{"minio", d.MinIO, &s.Data.MinIO, []string{runnerapi.DataAuto, runnerapi.DataShared, runnerapi.DataContainer}},
			}
			for _, x := range sets {
				if x.v == nil {
					continue
				}
				if !slices.Contains(x.allow, *x.v) {
					return s, nil, fieldErr("settings.data."+x.name, "must be one of %s", strings.Join(x.allow, ", "))
				}
				*x.dst, src["data."+x.name] = *x.v, l.Source
			}
		}
		for name, v := range p.Env {
			field := "settings.env." + name
			switch {
			case !envNameRE.MatchString(name):
				return s, nil, fieldErr("settings.env", "%q is not a valid name: letters, digits and _, not starting with a digit, at most 100", name)
			case strings.HasPrefix(strings.ToUpper(name), "SHIPLOG_"):
				return s, nil, fieldErr(field, "names starting with SHIPLOG_ are kept for shiplog")
			case len(v) > MaxEnvValue || !utf8.ValidString(v) || strings.ContainsRune(v, 0):
				return s, nil, fieldErr(field, "must be text of at most %d bytes", MaxEnvValue)
			}
			s.Env[name], src["env."+name] = v, l.Source
		}
		if len(s.Env) > MaxEnv {
			return s, nil, fieldErr("settings.env", "at most %d values", MaxEnv)
		}
		if p.MemoryMiB != nil {
			if *p.MemoryMiB < MinMemoryMiB {
				return s, nil, fieldErr("settings.memory_mib", "must be at least %d", MinMemoryMiB)
			}
			s.MemoryMiB, src["memory_mib"] = *p.MemoryMiB, l.Source
		}
		if p.DiskMiB != nil {
			if *p.DiskMiB < MinDiskMiB {
				return s, nil, fieldErr("settings.disk_mib", "must be at least %d", MinDiskMiB)
			}
			s.DiskMiB, src["disk_mib"] = *p.DiskMiB, l.Source
		}
		if err := mergeM4(&s, src, l); err != nil {
			return s, nil, err
		}
	}
	if len(s.Rules) > MaxRules {
		return s, nil, fieldErr("settings.rules", "at most %d rules in all, counting the project's and the template's", MaxRules)
	}
	if n := rulesBytes(s.Rules); n > MaxRulesBytes {
		return s, nil, fieldErr("settings.rules", "all rules together must be at most %d bytes, counting the project's and the template's", MaxRulesBytes)
	}
	if n, err := envBytes(s.Env); err != nil {
		return s, nil, err
	} else if n > MaxEnvBytes {
		return s, nil, fieldErr("settings.env", "all values together must be at most %d bytes as JSON", MaxEnvBytes)
	}
	if s.MemoryMiB > in.MaxMemoryMiB {
		s.MemoryMiB, src["memory_mib"] = in.MaxMemoryMiB, SourceCeiling
	}
	if s.DiskMiB > in.MaxDiskMiB {
		s.DiskMiB, src["disk_mib"] = in.MaxDiskMiB, SourceCeiling
	}
	return s, src, nil
}

// mergeM4 applies a layer's milestone 4 fields (agent, model, rules,
// prompt texts, labels).
func mergeM4(s *runnerapi.Settings, src Sources, l Layer) error {
	p := l.Partial
	if p.Agent != nil {
		if !slices.Contains(Agents, *p.Agent) {
			return fieldErr("settings.agent", "must be one of %s", strings.Join(Agents, ", "))
		}
		s.Agent, src["agent"] = *p.Agent, l.Source
	}
	if p.Model != nil {
		if !ModelRE.MatchString(*p.Model) {
			return fieldErr("settings.model", "letters, digits and . _ - [ ], at most 100")
		}
		s.Model, src["model"] = *p.Model, l.Source
	}
	for _, r := range p.Rules {
		r = strings.TrimSpace(r)
		if r == "" || len(r) > MaxRule || !utf8.ValidString(r) || strings.ContainsRune(r, 0) {
			return fieldErr("settings.rules", "each rule must be text of 1 to %d bytes", MaxRule)
		}
		src["rules."+strconv.Itoa(len(s.Rules))] = l.Source
		s.Rules = append(s.Rules, r)
	}
	texts := []struct {
		name string
		v    *string
		dst  *string
	}{{"prompt_before", p.PromptBefore, &s.PromptBefore}, {"prompt_after", p.PromptAfter, &s.PromptAfter}}
	for _, t := range texts {
		if t.v == nil {
			continue
		}
		if len(*t.v) > MaxPromptText || !utf8.ValidString(*t.v) || strings.ContainsRune(*t.v, 0) {
			return fieldErr("settings."+t.name, "must be text of at most %d bytes", MaxPromptText)
		}
		*t.dst, src[t.name] = strings.TrimSpace(*t.v), l.Source
	}
	if p.Labels != nil {
		labels := slices.Clone(*p.Labels)
		if labels == nil {
			labels = []string{}
		}
		for _, lb := range labels {
			if !LabelRE.MatchString(lb) {
				return fieldErr("settings.labels", "%q is not a label: lower-case letters, digits and -, at most 40", lb)
			}
		}
		slices.Sort(labels)
		labels = slices.Compact(labels)
		if len(labels) > MaxLabels {
			return fieldErr("settings.labels", "at most %d labels", MaxLabels)
		}
		s.Labels, src["labels"] = labels, l.Source
	}
	if p.IdleMinutes != nil {
		if *p.IdleMinutes < runnerapi.MinIdleMinutes || *p.IdleMinutes > runnerapi.MaxIdleMinutes {
			return fieldErr("settings.idle_minutes", "Use %d to %d minutes.", runnerapi.MinIdleMinutes, runnerapi.MaxIdleMinutes)
		}
		s.IdleMinutes, src["idle_minutes"] = *p.IdleMinutes, l.Source
	}
	return nil
}

func rulesBytes(rules []string) int {
	n := 0
	for _, r := range rules {
		n += len(r)
	}
	return n
}

// envBytes is the size of env as JSON, without HTML escapes (as the
// browser's JSON.stringify counts it).
func envBytes(env map[string]string) (int, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(env); err != nil {
		return 0, fmt.Errorf("plan: encode env: %w", err)
	}
	return b.Len() - 1, nil // Encode adds a newline
}

// InUI reports whether a repo path (relative to the repo root) is inside
// one of the config's types.ui paths.
func InUI(cfg *config.Config, p string) bool {
	p = path.Clean(strings.TrimPrefix(p, "/"))
	for _, u := range cfg.Types.UI {
		if p == u || strings.HasPrefix(p, u+"/") {
			return true
		}
	}
	return false
}

// Split sorts the config's services into UI services (dir inside
// types.ui), which a UI-only task runs itself, and backend services, which
// the project's shared backend runs. It refuses a config a UI-only task
// cannot use: no types.ui, a public service outside it, or a UI service
// that reads the task's data (a UI-only task has none of its own).
func Split(cfg *config.Config) (ui, backend []string, err error) {
	if len(cfg.Types.UI) == 0 {
		return nil, nil, errors.New(config.Path + " has no types.ui, so UI-only tasks are not possible; use full stack")
	}
	for _, s := range cfg.Services {
		if s.Dir == "" || !InUI(cfg, s.Dir) {
			if s.Public {
				return nil, nil, fmt.Errorf("the public service %s is not inside types.ui; a UI-only task must run it", s.Name)
			}
			backend = append(backend, s.Name)
			continue
		}
		for _, ref := range s.Refs() {
			for _, data := range []string{"postgres.", "redis.", "minio."} {
				if strings.HasPrefix(ref, data) {
					return nil, nil, fmt.Errorf("the UI service %s uses ${%s}, but a UI-only task has no data of its own; use full stack", s.Name, ref)
				}
			}
		}
		ui = append(ui, s.Name)
	}
	return ui, backend, nil
}

// Data decides where each data service of the config lives, with a
// reason, in the order backend, postgres, redis, minio. A data setting the
// runner's servers cannot meet is a *FieldError.
func Data(cfg *config.Config, s runnerapi.Settings, srv runnerapi.Servers) (out []runnerapi.Choice, err error) {
	d := cfg.Data
	if s.Type == runnerapi.TypeUI {
		if _, _, err := Split(cfg); err != nil {
			return nil, fieldErr("settings.type", "%s", err.Error())
		}
		if s.Data.Postgres != runnerapi.DataAuto || s.Data.Redis != runnerapi.DataAuto || s.Data.MinIO != runnerapi.DataAuto {
			return nil, fieldErr("settings.data", "a UI-only task uses the shared backend's data; data choices apply to full-stack tasks only")
		}
		out = []runnerapi.Choice{{Service: runnerapi.ChoiceBackend, Mode: runnerapi.ModeShared, Reason: "task type is UI only"}}
		const why = "the shared backend's data: every UI-only task of the project sees it"
		if d.Postgres != nil {
			out = append(out, runnerapi.Choice{Service: runnerapi.ChoicePostgres, Mode: runnerapi.ModeBackend, Reason: why})
		}
		if d.Redis != nil {
			out = append(out, runnerapi.Choice{Service: runnerapi.ChoiceRedis, Mode: runnerapi.ModeBackend, Reason: why})
		}
		if d.MinIO != nil {
			out = append(out, runnerapi.Choice{Service: runnerapi.ChoiceMinIO, Mode: runnerapi.ModeBackend, Reason: why})
		}
		return out, nil
	}
	out = []runnerapi.Choice{{Service: runnerapi.ChoiceBackend, Mode: runnerapi.ModeOwn, Reason: "task type is full stack"}}
	defer func() {
		// A data container is a service named after it in the namespace.
		for _, c := range out {
			if c.Mode == runnerapi.ModeContainer && c.Service != runnerapi.ChoiceRedis && slices.ContainsFunc(cfg.Services, func(s config.Service) bool { return s.Name == c.Service }) {
				out, err = nil, fieldErr("settings.data."+c.Service, "a %s container is named %s, and so is a service of %s; rename that service", c.Service, c.Service, config.Path)
				return
			}
		}
	}()
	const asked = "you asked for a new container"
	if pg := d.Postgres; pg != nil {
		problem := ""
		var missing []string
		for _, e := range pg.Extensions {
			if _, found := slices.BinarySearch(srv.PostgresExtensions, e); !found {
				missing = append(missing, e)
			}
		}
		switch {
		case srv.PostgresMajor == 0:
			problem = "this runner has no shared Postgres"
		case pg.Version != srv.PostgresMajor:
			problem = fmt.Sprintf("data.postgres.version is %d; the shared server runs %d", pg.Version, srv.PostgresMajor)
		case len(missing) > 0:
			problem = "the shared server lacks " + strings.Join(missing, ", ")
		}
		c := runnerapi.Choice{Service: runnerapi.ChoicePostgres, Mode: runnerapi.ModeShared}
		switch {
		case s.Data.Postgres == runnerapi.DataContainer:
			c.Mode, c.Reason = runnerapi.ModeContainer, asked
		case problem != "" && s.Data.Postgres == runnerapi.DataShared:
			return nil, fieldErr("settings.data.postgres", "cannot use the shared server: %s", problem)
		case problem != "":
			c.Mode, c.Reason = runnerapi.ModeContainer, problem
		case len(pg.Extensions) > 0:
			c.Reason = fmt.Sprintf("version %d and all %d extensions available", pg.Version, len(pg.Extensions))
		default:
			c.Reason = fmt.Sprintf("version %d available", pg.Version)
		}
		out = append(out, c)
	}
	if d.Redis != nil {
		// ponytail: no shared Redis yet (it needs data.redis.prefix_env and a
		// login per prefix); every task gets its own small container.
		why := "this project has no key prefix setting"
		if s.Data.Redis == runnerapi.DataContainer {
			why = asked
		}
		out = append(out, runnerapi.Choice{Service: runnerapi.ChoiceRedis, Mode: runnerapi.ModeContainer, Reason: why})
	}
	if d.MinIO != nil {
		c := runnerapi.Choice{Service: runnerapi.ChoiceMinIO, Mode: runnerapi.ModeShared, Reason: "default"}
		switch {
		case s.Data.MinIO == runnerapi.DataContainer:
			c.Mode, c.Reason = runnerapi.ModeContainer, asked
		case !srv.MinIO && s.Data.MinIO == runnerapi.DataShared:
			return nil, fieldErr("settings.data.minio", "cannot use the shared server: this runner has no shared MinIO")
		case !srv.MinIO:
			c.Mode, c.Reason = runnerapi.ModeContainer, "this runner has no shared MinIO"
		}
		out = append(out, c)
	}
	return out, nil
}
