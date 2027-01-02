package plan

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

var inst = Instance{MemoryMiB: 4096, MaxMemoryMiB: 6144, DiskMiB: 10240, MaxDiskMiB: 20480, IdleMinutes: 30}

func ptr[T any](v T) *T { return &v }

func TestMerge(t *testing.T) {
	s, src, err := Merge(inst,
		Layer{Source: SourceProject, Partial: Partial{Env: map[string]string{"A": "1", "B": "1"}, Data: &PartialData{Postgres: ptr("container")}}},
		Layer{Source: SourceTemplate, Partial: Partial{Type: ptr("ui"), MemoryMiB: ptr(8192)}},
		Layer{Source: SourceTask, Partial: Partial{Env: map[string]string{"B": "2"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if s.Type != "ui" || src["type"] != SourceTemplate {
		t.Errorf("type = %q from %q", s.Type, src["type"])
	}
	if s.MemoryMiB != 6144 || src["memory_mib"] != SourceCeiling {
		t.Errorf("memory = %d from %q, want the ceiling", s.MemoryMiB, src["memory_mib"])
	}
	if s.Env["A"] != "1" || s.Env["B"] != "2" || src["env.B"] != SourceTask || src["env.A"] != SourceProject {
		t.Errorf("env = %v sources %v", s.Env, src)
	}
	if s.Data.Postgres != "container" || s.Data.Redis != "auto" || src["data.redis"] != SourceBuiltIn {
		t.Errorf("data = %+v", s.Data)
	}
	if s.DiskMiB != 10240 {
		t.Errorf("disk = %d", s.DiskMiB)
	}
}

func TestMergeEnvBytesLimit(t *testing.T) {
	// 7 x 4096 bytes plus names and quotes stays under MaxEnvBytes.
	if _, _, err := Merge(inst, Layer{Source: SourceTask, Partial: Partial{Env: bigEnv(7, MaxEnvValue, "<")}}); err != nil {
		t.Fatalf("7 full values: %v", err)
	}
}

// bigEnv has n values of size bytes made of c.
func bigEnv(n, size int, c string) map[string]string {
	env := map[string]string{}
	for i := range n {
		env["V"+strconv.Itoa(i)] = strings.Repeat(c, size)
	}
	return env
}

func TestMergeRefuses(t *testing.T) {
	cases := []struct {
		p     Partial
		field string
	}{
		{Partial{Type: ptr("backend")}, "settings.type"},
		{Partial{Data: &PartialData{Redis: ptr("shared")}}, "settings.data.redis"},
		{Partial{Env: map[string]string{"1X": ""}}, "settings.env"},
		{Partial{Env: map[string]string{"shiplog_x": ""}}, "settings.env.shiplog_x"},
		{Partial{Env: map[string]string{"X": "a\x00"}}, "settings.env.X"},
		{Partial{MemoryMiB: ptr(10)}, "settings.memory_mib"},
		{Partial{DiskMiB: ptr(10)}, "settings.disk_mib"},
		{Partial{IdleMinutes: ptr(4)}, "settings.idle_minutes"},
		{Partial{IdleMinutes: ptr(1441)}, "settings.idle_minutes"},
		{Partial{Agent: ptr("gpt")}, "settings.agent"},
		// Each value passes alone, but together they would not fit tasks.settings.
		{Partial{Env: bigEnv(20, 4000, "a")}, "settings.env"},
		// Control characters grow 6x as JSON.
		{Partial{Env: bigEnv(2, 4000, "\x01")}, "settings.env"},
	}
	for _, tc := range cases {
		_, _, err := Merge(inst, Layer{Source: SourceTask, Partial: tc.p})
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != tc.field {
			t.Errorf("%+v: err = %v, want field %s", tc.p, err, tc.field)
		}
	}
}

func TestParseLayer(t *testing.T) {
	p, err := ParseLayer([]byte(`{"type":"ui","data":{"minio":"shared"}}`))
	if err != nil || *p.Type != "ui" || *p.Data.MinIO != "shared" || p.Data.Postgres != nil {
		t.Fatalf("p = %+v err = %v", p, err)
	}
	if _, err := ParseLayer([]byte(`{"typo":1}`)); err == nil {
		t.Error("unknown field accepted")
	}
	if p, err := ParseLayer(nil); err != nil || p.Type != nil {
		t.Errorf("empty: %+v %v", p, err)
	}
}

func uiConfig() *config.Config {
	return &config.Config{
		Services: []config.Service{
			{Name: "api", Dir: "backend", Env: map[string]string{"DB": "${postgres.url}"}},
			{Name: "web", Dir: "frontend", Public: true, Env: map[string]string{"API": "${services.api.url}"}},
		},
		Data:  config.Data{Postgres: &config.Postgres{Version: 17, Extensions: []string{"pg_trgm", "vector"}}, Redis: &config.Redis{Version: 7}},
		Types: config.Types{UI: []string{"frontend"}},
	}
}

func TestSplit(t *testing.T) {
	ui, be, err := Split(uiConfig())
	if err != nil || strings.Join(ui, ",") != "web" || strings.Join(be, ",") != "api" {
		t.Fatalf("ui=%v backend=%v err=%v", ui, be, err)
	}
	c := uiConfig()
	c.Types.UI = nil
	if _, _, err := Split(c); err == nil {
		t.Error("no types.ui accepted")
	}
	c = uiConfig()
	c.Services[1].Env["DB"] = "${postgres.url}"
	if _, _, err := Split(c); err == nil || !strings.Contains(err.Error(), "postgres.url") {
		t.Errorf("UI service with data: %v", err)
	}
	c = uiConfig()
	c.Services[1].Dir = ""
	if _, _, err := Split(c); err == nil || !strings.Contains(err.Error(), "public service web") {
		t.Errorf("public outside types.ui: %v", err)
	}
	if !InUI(uiConfig(), "frontend/app/page.tsx") || InUI(uiConfig(), "frontend-old/x") || InUI(uiConfig(), "backend/main.go") {
		t.Error("InUI")
	}
}

func TestData(t *testing.T) {
	full := BuiltIn(inst)
	srv := runnerapi.Servers{PostgresMajor: 17, PostgresExtensions: []string{"pg_trgm", "vector"}, MinIO: true}
	modes := func(cs []runnerapi.Choice) string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Service+"="+c.Mode)
		}
		return strings.Join(out, " ")
	}
	cs, err := Data(uiConfig(), full, srv)
	if err != nil || modes(cs) != "backend=own postgres=shared redis=container" {
		t.Errorf("full: %s %v", modes(cs), err)
	}
	if cs[1].Reason != "version 17 and all 2 extensions available" {
		t.Errorf("reason = %q", cs[1].Reason)
	}
	cs, err = Data(uiConfig(), full, runnerapi.Servers{PostgresMajor: 17, PostgresExtensions: []string{"pg_trgm"}})
	if err != nil || cs[1].Mode != "container" || cs[1].Reason != "the shared server lacks vector" {
		t.Errorf("missing extension: %+v %v", cs, err)
	}
	pinned := full
	pinned.Data.Postgres = "shared"
	if _, err := Data(uiConfig(), pinned, runnerapi.Servers{PostgresMajor: 18}); err == nil {
		t.Error("shared asked on a server of another version accepted")
	}
	ui := full
	ui.Type = "ui"
	cs, err = Data(uiConfig(), ui, srv)
	if err != nil || modes(cs) != "backend=shared postgres=backend redis=backend" {
		t.Errorf("ui: %s %v", modes(cs), err)
	}
	ui.Data.MinIO = "container"
	if _, err := Data(uiConfig(), ui, srv); err == nil {
		t.Error("data choice on a UI-only task accepted")
	}
	c := uiConfig()
	c.Services = append(c.Services, config.Service{Name: "postgres"})
	if _, err := Data(c, runnerapi.Settings{Type: "full", Data: runnerapi.DataSettings{Postgres: "container"}}, srv); err == nil {
		t.Error("container named like a service accepted")
	}
	c = uiConfig()
	c.Data = config.Data{MinIO: &config.MinIO{}}
	if cs, _ := Data(c, full, runnerapi.Servers{}); modes(cs) != "backend=own minio=container" {
		t.Errorf("no shared minio: %s", modes(cs))
	}
}

func TestMergeM4(t *testing.T) {
	s, src, err := Merge(inst,
		Layer{Source: SourceProject, Partial: Partial{Rules: []string{"Use existing components"}, Labels: &[]string{"gpu", "big"}}},
		Layer{Source: SourceTemplate, Partial: Partial{Rules: []string{" Check at 375px "}, PromptAfter: ptr("Then run the tests.")}},
		Layer{Source: SourceTask, Partial: Partial{Model: ptr("claude-opus-4-1"), Labels: &[]string{"big", "big"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Rules) != 2 || s.Rules[1] != "Check at 375px" || src["rules.0"] != SourceProject || src["rules.1"] != SourceTemplate {
		t.Errorf("rules = %q sources %v", s.Rules, src)
	}
	if s.Agent != "claude" || src["agent"] != SourceBuiltIn || s.Model != "claude-opus-4-1" || src["model"] != SourceTask {
		t.Errorf("agent %q model %q", s.Agent, s.Model)
	}
	if len(s.Labels) != 1 || s.Labels[0] != "big" || src["labels"] != SourceTask {
		t.Errorf("labels = %q from %q, want the task's, deduplicated", s.Labels, src["labels"])
	}
	if s.PromptAfter != "Then run the tests." || src["prompt_after"] != SourceTemplate || s.PromptBefore != "" {
		t.Errorf("prompt texts %q %q", s.PromptBefore, s.PromptAfter)
	}
	// An empty label list clears the earlier layer's.
	s, _, err = Merge(inst, Layer{Source: SourceProject, Partial: Partial{Labels: &[]string{"gpu"}}}, Layer{Source: SourceTask, Partial: Partial{Labels: &[]string{}}})
	if err != nil || len(s.Labels) != 0 || s.Labels == nil {
		t.Errorf("cleared labels = %#v, %v", s.Labels, err)
	}
	// BuiltIn lists are never nil, so the JSON shows [].
	if b := BuiltIn(inst); b.Rules == nil || b.Labels == nil {
		t.Error("built-in lists are nil")
	}
}

func TestMergeM4Refuses(t *testing.T) {
	many := make([]string, MaxRules+1)
	for i := range many {
		many[i] = "r"
	}
	cases := []struct {
		layers []Layer
		field  string
	}{
		{[]Layer{{SourceTask, Partial{Agent: ptr("gpt")}}}, "settings.agent"},
		{[]Layer{{SourceTask, Partial{Model: ptr("a b")}}}, "settings.model"},
		{[]Layer{{SourceTask, Partial{Rules: []string{"  "}}}}, "settings.rules"},
		{[]Layer{{SourceTask, Partial{Rules: []string{strings.Repeat("x", MaxRule+1)}}}}, "settings.rules"},
		{[]Layer{{SourceTask, Partial{Rules: many}}}, "settings.rules"},
		// Each layer passes alone; together they pass the byte limit.
		{[]Layer{
			{SourceProject, Partial{Rules: []string{strings.Repeat("x", MaxRule), strings.Repeat("x", MaxRule)}}},
			{SourceTemplate, Partial{Rules: []string{strings.Repeat("x", MaxRule), strings.Repeat("x", MaxRule)}}},
			{SourceTask, Partial{Rules: []string{strings.Repeat("x", 200)}}},
		}, "settings.rules"},
		{[]Layer{{SourceTask, Partial{PromptBefore: ptr(strings.Repeat("x", MaxPromptText+1))}}}, "settings.prompt_before"},
		{[]Layer{{SourceTask, Partial{Labels: &[]string{"GPU"}}}}, "settings.labels"},
		{[]Layer{{SourceTask, Partial{Labels: &[]string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}}}}, "settings.labels"},
	}
	for _, tc := range cases {
		_, _, err := Merge(inst, tc.layers...)
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != tc.field {
			t.Errorf("%+v: err = %v, want field %s", tc.layers, err, tc.field)
		}
	}
}

func TestMergeIdleMinutes(t *testing.T) {
	s, src, err := Merge(inst)
	if err != nil || s.IdleMinutes != 30 || src["idle_minutes"] != SourceBuiltIn {
		t.Fatalf("built-in: %d from %q, %v", s.IdleMinutes, src["idle_minutes"], err)
	}
	s, src, err = Merge(inst,
		Layer{Source: SourceProject, Partial: Partial{IdleMinutes: ptr(5), Agent: ptr("codex")}},
		Layer{Source: SourceTask, Partial: Partial{IdleMinutes: ptr(1440)}})
	if err != nil || s.IdleMinutes != 1440 || src["idle_minutes"] != SourceTask || s.Agent != "codex" {
		t.Fatalf("layers: %d from %q agent %q, %v", s.IdleMinutes, src["idle_minutes"], s.Agent, err)
	}
	bad := inst
	bad.IdleMinutes = 4
	if bad.Check() == nil {
		t.Error("Check accepted 4 idle minutes")
	}
	if inst.Check() != nil {
		t.Error("Check refused the test instance")
	}
}
