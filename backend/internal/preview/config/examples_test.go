package config

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
)

func parseFile(t *testing.T, path string) *Config {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(body)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return c
}

func publicServices(c *Config) []string {
	var out []string
	for _, s := range c.Services {
		if s.Public {
			out = append(out, s.Name)
		}
	}
	return out
}

func TestNotesSampleConfig(t *testing.T) {
	c := parseFile(t, "../../../../examples/notes/.shiplog/preview.yml")
	if c.Image != "" || c.Prepare != nil || len(c.Services) != 2 {
		t.Fatalf("image %q prepare %+v services %d", c.Image, c.Prepare, len(c.Services))
	}
	if got := publicServices(c); !slices.Equal(got, []string{"web"}) {
		t.Fatalf("public services %v", got)
	}
	api, web := c.Services[0], c.Services[1]
	if api.Name != "api" || api.Dir != "api" || api.Port != 8080 || api.Ready != "/ready" ||
		web.Name != "web" || web.Dir != "web" || web.Port != 3000 {
		t.Fatalf("services %+v", c.Services)
	}
	pg := c.Data.Postgres
	if pg == nil || pg.Version != 17 || pg.Migrate != "psql -v ON_ERROR_STOP=1 -1 -f db/schema.sql" ||
		pg.SeedRun != "" || !slices.Equal(pg.SeedFiles, []string{"db/seed.sql"}) || c.Data.Redis != nil || c.Data.MinIO != nil {
		t.Fatalf("data %+v postgres %+v", c.Data, pg)
	}
	env, err := c.Env(Values{
		PreviewURL: "https://1-notes-x.p.example.com", PreviewHost: "1-notes-x", Key: bytes.Repeat([]byte{5}, 32),
		Postgres: &PostgresValues{Host: "h", Port: 5432, User: "u", Password: "p", Database: "d"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if env["api"]["DATABASE_URL"] != "postgres://u:p@h:5432/d?sslmode=disable" || env["web"]["API_URL"] != "http://api:8080" {
		t.Fatalf("env %v", env)
	}
}

func TestShiplogOwnConfig(t *testing.T) {
	c := parseFile(t, "../../../../.shiplog/preview.yml")
	if c.Prepare == nil || !slices.Equal(c.Prepare.Secrets, []string{"KIT_READ_TOKEN"}) {
		t.Fatalf("prepare %+v", c.Prepare)
	}
	if got := strings.Join(c.SecretNames(), ","); got != "KIT_READ_TOKEN" {
		t.Fatalf("secret names %q", got)
	}
	if got := publicServices(c); !slices.Equal(got, []string{"frontend"}) {
		t.Fatalf("public services %v", got)
	}
	pg := c.Data.Postgres
	if pg == nil || pg.Version != 17 || pg.Migrate != "" || pg.SeedRun != "" || pg.SeedFiles != nil {
		t.Fatalf("postgres %+v", pg)
	}
	env, err := c.Env(Values{
		PreviewURL: "https://1-sl-x.p.example.com", PreviewHost: "1-sl-x", Key: bytes.Repeat([]byte{9}, 32),
		Postgres: &PostgresValues{Host: "h", Port: 5432, User: "u", Password: "p", Database: "d"},
	})
	if err != nil {
		t.Fatal(err)
	}
	be := env["backend"]
	if be["SHIPLOG_DATABASE_URL"] != "postgres://u:p@h:5432/d?sslmode=disable" || be["SHIPLOG_PUBLIC_URL"] != "https://1-sl-x.p.example.com" ||
		env["frontend"]["BACKEND_URL"] != "http://backend:8080" || env["frontend"]["NEXT_ALLOWED_DEV_ORIGINS"] != "https://1-sl-x.p.example.com" {
		t.Fatalf("env %v", env)
	}
	// Development secrets come from ${random.*}: distinct and at least
	// 32 characters (config.go and setup.MinTokenLen).
	seen := map[string]bool{}
	for _, k := range []string{"SHIPLOG_JWT_SECRET", "SHIPLOG_COOKIE_SECRET", "SHIPLOG_ENCRYPTION_KEY", "SHIPLOG_SETUP_TOKEN"} {
		v := be[k]
		if len(v) < 32 || seen[v] {
			t.Fatalf("%s = %q: want a distinct value of at least 32 characters", k, v)
		}
		seen[v] = true
	}
}
