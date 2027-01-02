package data

import (
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
)

func TestNames(t *testing.T) {
	const id = "0f8e2c1a-1b2c-4d5e-8f90-a1b2c3d4e5f6"
	if got := TaskDatabase("abcd1234", id); got != "sl_abcd1234_0f8e2c1a1b2c4d5e8f90a1b2c3d4e5f6" || len(got) > 63 {
		t.Errorf("TaskDatabase = %q", got)
	}
	if got := TaskBucket("abcd1234", id); got != "sl-abcd1234-0f8e2c1a1b2c4d5e8f90a1b2c3d4e5f6" || len(got) > 63 {
		t.Errorf("TaskBucket = %q", got)
	}
	if got := TaskAccessKey("abcd1234", id); got != "slabcd12340f8e2c1a1b" || len(got) != 20 {
		t.Errorf("TaskAccessKey = %q", got)
	}
	if got := TaskSecretKey(PrepareKey(PrepareInput{})); len(got) != 40 {
		t.Errorf("TaskSecretKey = %q, MinIO accepts at most 40 characters", got)
	}
	if got := TaskIDFromHex(taskHex(id)); got != id {
		t.Errorf("TaskIDFromHex round trip = %q", got)
	}
	if got := TemplateName("abcd1234", PrepareKey(PrepareInput{})); len(got) != len("sl_abcd1234_t_")+20 {
		t.Errorf("TemplateName = %q", got)
	}
}

func TestKeysChangeWithInputs(t *testing.T) {
	base := TemplateInput{ProjectID: "p", Repo: "o/r", Ref: "main", Postgres: config.Postgres{Version: 16, Migrate: "m"},
		Watched: map[string]string{"a": "1", "b": "2"}}
	same := base
	same.Watched = map[string]string{"b": "2", "a": "1"}
	if TemplateKey(base) != TemplateKey(same) {
		t.Fatal("key depends on map order")
	}
	for name, change := range map[string]func(*TemplateInput){
		"ref":     func(in *TemplateInput) { in.Ref = "dev" },
		"migrate": func(in *TemplateInput) { in.Postgres.Migrate = "m2" },
		"watched": func(in *TemplateInput) { in.Watched = map[string]string{"a": "9", "b": "2"} },
		"prepare": func(in *TemplateInput) { in.PrepareKey = "x" },
	} {
		c := base
		change(&c)
		if TemplateKey(c) == TemplateKey(base) {
			t.Errorf("changing %s keeps the key", name)
		}
	}
}

func TestPrepareKeyChangesWithInputs(t *testing.T) {
	base := PrepareInput{ProjectID: "p", Repo: "o/r", Ref: "main", Image: "i", Run: []string{"bun install"}, Commit: "c1"}
	for name, change := range map[string]func(*PrepareInput){
		"commit (no watch)": func(in *PrepareInput) { in.Commit = "c2" },
		"task (not shared)": func(in *PrepareInput) { in.TaskID = "t" },
		"private repos":     func(in *PrepareInput) { in.PrivateRepos = []string{"o/kit"} },
		"secrets":           func(in *PrepareInput) { in.Secrets = []string{"KIT_READ_TOKEN"} },
		"watched":           func(in *PrepareInput) { in.Watched = map[string]string{"bun.lock": "9"} },
	} {
		c := base
		change(&c)
		if PrepareKey(c) == PrepareKey(base) {
			t.Errorf("changing %s keeps the key", name)
		}
	}
}

// Poisoned cache (security.md): only the base branch shares results.
func TestShared(t *testing.T) {
	for _, c := range []struct {
		ref, base string
		want      bool
	}{{"main", "main", true}, {"feat/x", "main", false}, {"main", "", false}, {"", "", false}} {
		if got := Shared(c.ref, c.base); got != c.want {
			t.Errorf("Shared(%q, %q) = %v", c.ref, c.base, got)
		}
	}
	a := TemplateInput{ProjectID: "p", Ref: "feat/x", TaskID: "t1"}
	b := a
	b.TaskID = "t2"
	if TemplateKey(a) == TemplateKey(b) {
		t.Error("two tasks on an unshared ref share a template")
	}
}

func TestTemplateStale(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		name string
		tpl  Template
		want bool
	}{
		{"building now", Template{LastUsed: now.Add(-10 * time.Minute)}, false},
		{"build abandoned", Template{LastUsed: now.Add(-2 * time.Hour)}, true},
		{"no comment", Template{}, true},
		{"ready, used today", Template{Ready: true, LastUsed: now.Add(-time.Hour)}, false},
		{"ready, idle", Template{Ready: true, LastUsed: now.Add(-TemplateMaxIdle - time.Minute)}, true},
	} {
		if got := c.tpl.Stale(now); got != c.want {
			t.Errorf("%s: Stale = %v", c.name, got)
		}
	}
}
