package data

import (
	"testing"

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
