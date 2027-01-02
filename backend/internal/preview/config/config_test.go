package config

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const twoServices = `version: 1
image: node:22-alpine
services:
  web:
    dir: frontend
    run: npm ci && npm run dev -- --host 0.0.0.0 --port 3000
    port: 3000
    public: true
    ready: /
    ready_timeout: 300s
    env:
      PUBLIC_URL: ${preview.url}
      ALLOWED_HOST: ${preview.host}
      API_URL: ${services.api.url}/v1
      LITERAL: "$${not.a.ref}"
      PORT: 3000
  api:
    dir: backend/cmd/api
    run: go run .
    port: 8090
    memory: 2048
    env:
      SECRET_KEY: ${random.secret_key}
      COOKIE_KEY: ${random.cookie}
`

func TestParseTwoServices(t *testing.T) {
	c, err := Parse([]byte(twoServices))
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != 1 || c.Image != "node:22-alpine" || len(c.Services) != 2 {
		t.Fatalf("got %+v", c)
	}
	api, web := c.Services[0], c.Services[1]
	if api.Name != "api" || web.Name != "web" {
		t.Fatalf("services not sorted: %s, %s", api.Name, web.Name)
	}
	if api.Dir != "backend/cmd/api" || api.Port != 8090 || api.Public || api.Ready != "" ||
		api.ReadyTimeout != 120*time.Second || api.MemoryMiB != 2048 {
		t.Errorf("api = %+v", api)
	}
	if web.Dir != "frontend" || !web.Public || web.Ready != "/" || web.ReadyTimeout != 300*time.Second || web.MemoryMiB != 1024 {
		t.Errorf("web = %+v", web)
	}
	if web.Env["API_URL"] != "${services.api.url}/v1" {
		t.Errorf("raw env changed: %q", web.Env["API_URL"])
	}

	key := bytes.Repeat([]byte{7}, 32)
	env, err := c.Env(Values{PreviewURL: "https://1-shop-abc.preview.example.com", PreviewHost: "1-shop-abc", Key: key})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]string{
		"web": {
			"PUBLIC_URL":   "https://1-shop-abc.preview.example.com",
			"ALLOWED_HOST": "1-shop-abc",
			"API_URL":      "http://api:8090/v1",
			"LITERAL":      "${not.a.ref}",
			"PORT":         "3000",
		},
		"api": {
			"SECRET_KEY": runnerapi.Derive(key, "random.secret_key"),
			"COOKIE_KEY": runnerapi.Derive(key, "random.cookie"),
		},
	}
	for svc, vars := range want {
		for k, v := range vars {
			if env[svc][k] != v {
				t.Errorf("%s.%s = %q, want %q", svc, k, env[svc][k], v)
			}
		}
		if len(env[svc]) != len(vars) {
			t.Errorf("%s has %d vars, want %d", svc, len(env[svc]), len(vars))
		}
	}
	if env["api"]["SECRET_KEY"] == env["api"]["COOKIE_KEY"] {
		t.Error("random values must differ by name")
	}
}

func TestParseSmallest(t *testing.T) {
	c, err := Parse([]byte("version: 1\nimage: node:22\nservices:\n  web: { run: npm run dev, port: 3000, public: true }\n"))
	if err != nil {
		t.Fatal(err)
	}
	env, err := c.Env(Values{})
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := env["web"]; !ok || m == nil || len(m) != 0 {
		t.Errorf("env[web] = %#v, want empty non-nil map", m)
	}
}

func TestParseErrors(t *testing.T) {
	const head = "version: 1\nimage: node:22\nservices:\n"
	svc := func(extra string) string {
		return head + "  web:\n    run: npm start\n    port: 3000\n    public: true\n" + extra
	}
	cases := []struct {
		name, body, want string
	}{
		{"empty", "", "preview.yml:1: file is empty"},
		{"comment only", "# nothing\n", "preview.yml:1: file is empty"},
		{"bad yaml", "version: 1\nimage: [\n", "preview.yml:2: invalid YAML: did not find expected node content"},
		{"two documents", svc("") + "---\nversion: 1\n", "only one YAML document"},
		{"not a mapping", "- a\n- b\n", "preview.yml:1: file: must be a mapping"},
		{"too big", "version: 1\n#" + strings.Repeat("x", 64<<10), "larger than 64 KiB"},
		{"anchor", head + "  web: &w\n    run: x\n    port: 1\n    public: true\n  api: *w\n", "preview.yml:4: anchors and aliases"},
		{"duplicate key", "version: 1\nversion: 1\nimage: node\nservices: {web: {run: x, port: 1, public: true}}\n", `preview.yml:2: version: duplicate key`},
		{"unknown top", svc("") + "extra: 1\n", `preview.yml:8: unknown key "extra"`},
		{"unknown service key", svc("    command: x\n"), `preview.yml:8: unknown key "services.web.command"`},
		{"checks", svc("") + "checks: {}\n", `"checks" is not supported yet`},
		{"types unknown", svc("") + "types: {api: [x]}\n", `unknown key "types.api"`},
		{"types ui root", svc("") + "types: {ui: [.]}\n", `types.ui: "." must name a file or folder`},
		{"types ui outside", svc("") + "types: {ui: [../x]}\n", `types.ui: "../x"`},
		{"service image", svc("    image: go:1\n"), `preview.yml:8: "services.web.image" is not supported yet`},

		{"version missing", "image: node\nservices: {web: {run: x, port: 1, public: true}}\n", "version: is required"},
		{"version 2", "version: 2\nimage: node\nservices: {web: {run: x, port: 1, public: true}}\n", "preview.yml:1: version: must be 1, got 2"},
		{"version text", "version: one\nimage: node\nservices: {web: {run: x, port: 1, public: true}}\n", "version: must be a whole number"},
		{"image upper", "version: 1\nimage: Node:22\nservices: {web: {run: x, port: 1, public: true}}\n", "preview.yml:2: image: \"Node:22\" is not a valid image"},
		{"image space", "version: 1\nimage: node 22\nservices: {web: {run: x, port: 1, public: true}}\n", "is not a valid image"},
		{"image null", "version: 1\nimage:\nservices: {web: {run: x, port: 1, public: true}}\n", "image: must be a text value"},

		{"services missing", "version: 1\nimage: node\n", "services: is required"},
		{"services empty", head + "  {}\n", "at least one service"},
		{"services list", head + "  - web\n", "services: must be a mapping"},
		{"nine services", head + nine(), "at most 8 services, got 9"},
		{"service name upper", head + "  Web: {run: x, port: 1, public: true}\n", `services.Web: service name must be a DNS label`},
		{"service name digit", head + "  1web: {run: x, port: 1, public: true}\n", "must be a DNS label"},
		{"service name long", head + "  " + strings.Repeat("a", 64) + ": {run: x, port: 1, public: true}\n", "must be a DNS label"},
		{"no public", head + "  web: {run: x, port: 1}\n", "exactly one service must have public: true, found 0"},
		{"two public", head + "  web: {run: x, port: 1, public: true}\n  api: {run: x, port: 2, public: true}\n", "found 2"},
		{"public text", head + "  web: {run: x, port: 1, public: yes please}\n", "public: must be true or false"},
		{"run missing", head + "  web: {port: 1, public: true}\n", "services.web.run: is required"},
		{"run blank", head + "  web: {run: \"  \", port: 1, public: true}\n", "run: must not be empty"},
		{"port missing", head + "  web: {run: x, public: true}\n", "services.web.port: is required"},
		{"port zero", head + "  web: {run: x, port: 0, public: true}\n", "port: must be between 1 and 65535, got 0"},
		{"port big", head + "  web: {run: x, port: 65536, public: true}\n", "got 65536"},
		{"port text", head + "  web: {run: x, port: \"3000\", public: true}\n", "port: must be a whole number"},

		{"dir dotdot", svc("    dir: ../etc\n"), `preview.yml:8: services.web.dir: must not contain ".."`},
		{"dir inner dotdot", svc("    dir: a/../../b\n"), "must be a clean path"},
		{"dir absolute", svc("    dir: /etc\n"), "must be relative"},
		{"dir backslash", svc("    dir: 'a\\b'\n"), `not "\"`},
		{"dir unclean", svc("    dir: a//b/\n"), `must be a clean path, such as "a/b"`},
		{"dir dot slash", svc("    dir: ./a\n"), "must be a clean path"},
		{"dir shell", svc("    dir: a;rm\n"), "may hold only"},

		{"ready relative", svc("    ready: health\n"), `ready: must be an HTTP path starting with "/"`},
		{"ready space", svc("    ready: /a b\n"), "must be an HTTP path"},
		{"timeout bad", svc("    ready_timeout: soon\n"), "ready_timeout: must be a duration such as 300s"},
		{"timeout no unit", svc("    ready_timeout: 300\n"), "must be a duration"},
		{"timeout big", svc("    ready_timeout: 901s\n"), "must be between 1s and 15m0s"},
		{"timeout negative", svc("    ready_timeout: -5s\n"), "must be between"},
		{"memory low", svc("    memory: 127\n"), "memory: must be between 128 and 8192 MiB, got 127"},
		{"memory high", svc("    memory: 8193\n"), "got 8193"},

		{"env list", svc("    env: [A]\n"), "services.web.env: must be a mapping"},
		{"env bad name", svc("    env:\n      1A: x\n"), "preview.yml:9: services.web.env.1A: not a valid environment variable name"},
		{"env dash name", svc("    env:\n      A-B: x\n"), "not a valid environment variable name"},
		{"env null", svc("    env:\n      A:\n"), `services.web.env.A: must be a value; use "" for an empty one`},
		{"env nested", svc("    env:\n      A: {b: c}\n"), "must be a value"},
		{"env unknown ref", svc("    env:\n      A: ${secret.X}\n"), "preview.yml:9: services.web.env.A: unknown value ${secret.X}; use preview.url"},
		{"env unknown postgres field", svc("    env:\n      A: ${postgres.uri}\n"), "unknown value ${postgres.uri}"},
		{"env unknown service", svc("    env:\n      A: ${services.db.url}\n"), `no service named "db"`},
		{"env bad random", svc("    env:\n      A: ${random.Bad-Name}\n"), "random names are"},
		{"env long random", svc("    env:\n      A: ${random." + strings.Repeat("a", 41) + "}\n"), "random names are"},
		{"env unterminated", svc("    env:\n      A: \"x ${preview.url\"\n"), "unterminated ${"},
		{"env empty ref", svc("    env:\n      A: ${}\n"), "unknown value ${}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse([]byte(tc.body))
			if err == nil {
				t.Fatalf("no error, got %+v", c)
			}
			if c != nil {
				t.Error("config returned with an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q\nwant it to contain %q", err, tc.want)
			}
			for _, line := range strings.Split(err.Error(), "\n") {
				if !strings.HasPrefix(line, "preview.yml:") {
					t.Errorf("error line %q has no location", line)
				}
			}
		})
	}
}

func nine() string {
	var b strings.Builder
	for i := range 9 {
		b.WriteString("  s" + string(rune('a'+i)) + ": {run: x, port: 1}\n")
	}
	return b.String()
}

func TestParseCollectsAllErrorsInLineOrder(t *testing.T) {
	_, err := Parse([]byte("version: 2\nimage: node\nservices:\n  web: {run: x, port: 0, public: true}\nchecks: {}\n"))
	if err == nil {
		t.Fatal("no error")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "preview.yml:1:") ||
		!strings.HasPrefix(lines[1], "preview.yml:4:") || !strings.HasPrefix(lines[2], "preview.yml:5:") {
		t.Fatalf("got %q", lines)
	}
}

func TestValidImages(t *testing.T) {
	for _, img := range []string{
		"node", "node:22-alpine", "library/node:22", "ghcr.io/acme/app:v1.2.3",
		"localhost:5000/app", "registry.example.com:443/team/app_x:latest",
		"golang@sha256:" + strings.Repeat("a", 64), "a.b/c__d/e-f:1@sha256:" + strings.Repeat("0", 64),
	} {
		if !imageRE.MatchString(img) {
			t.Errorf("%q refused", img)
		}
	}
	for _, img := range []string{"", "Node", "node:", ":22", "node:-x", "a//b", "node@sha256:abc", "-node", "node:22 ; rm"} {
		if imageRE.MatchString(img) {
			t.Errorf("%q accepted", img)
		}
	}
}

func TestEnv(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	full := Values{PreviewURL: "https://h.example.com", PreviewHost: "h", Key: key}
	cases := []struct {
		name, raw, want, err string
		v                    Values
	}{
		{name: "plain", raw: "abc", want: "abc", v: full},
		{name: "lone dollar", raw: "a$b $ {x} $", want: "a$b $ {x} $", v: full},
		{name: "escape", raw: "$${a}", want: "${a}", v: full},
		{name: "escape then ref", raw: "$${x}${preview.host}", want: "${x}h", v: full},
		{name: "several", raw: "${preview.url}/${preview.host}", want: "https://h.example.com/h", v: full},
		{name: "self url", raw: "${services.web.url}", want: "http://web:3000", v: full},
		{name: "url through the runner", raw: "${services.web.url}/api", want: "http://runner:8081/backend/x/web/api",
			v: Values{Key: key, ServiceURLs: map[string]string{"web": "http://runner:8081/backend/x/web"}}},
		{name: "unknown service", raw: "${services.db.url}", err: `service web: env X: ${services.db.url}: no service named "db"`, v: full},
		{name: "unknown", raw: "${foo}", err: "service web: env X: unknown value ${foo}", v: full},
		{name: "unterminated", raw: "${preview.url", err: "service web: env X: unterminated", v: full},
		{name: "no key", raw: "${random.a}", err: "no preview key", v: Values{PreviewURL: "u", PreviewHost: "h"}},
		{name: "no url", raw: "${preview.url}", err: "${preview.url} has no value", v: Values{Key: key}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{Services: []Service{{Name: "web", Port: 3000, Env: map[string]string{"X": tc.raw}}}}
			env, err := c.Env(tc.v)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if env["web"]["X"] != tc.want {
				t.Errorf("got %q, want %q", env["web"]["X"], tc.want)
			}
		})
	}
}

func TestTypesAndRefs(t *testing.T) {
	c, err := Parse([]byte("version: 1\nimage: node\nservices:\n  web:\n    dir: web\n    run: x\n    port: 3000\n    public: true\n" +
		"    env: {A: '${services.api.url}', B: '${services.api.url}/x', C: '${preview.url}'}\n" +
		"  api: {run: y, port: 8080}\ntypes:\n  ui: [web, shared/ui]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Types.UI, ","); got != "web,shared/ui" {
		t.Errorf("types.ui = %q", got)
	}
	if got := strings.Join(c.Services[1].Refs(), ","); got != "preview.url,services.api.url" {
		t.Errorf("refs = %q", got)
	}
}

func TestRandomIsStablePerKey(t *testing.T) {
	c := &Config{Services: []Service{{Name: "web", Port: 1, Env: map[string]string{"S": "${random.s}"}}}}
	a, _ := c.Env(Values{Key: bytes.Repeat([]byte{1}, 32)})
	b, _ := c.Env(Values{Key: bytes.Repeat([]byte{1}, 32)})
	d, _ := c.Env(Values{Key: bytes.Repeat([]byte{2}, 32)})
	if a["web"]["S"] != b["web"]["S"] || a["web"]["S"] == d["web"]["S"] || len(a["web"]["S"]) != 64 {
		t.Errorf("a=%q b=%q d=%q", a["web"]["S"], b["web"]["S"], d["web"]["S"])
	}
}

func TestParseOneB(t *testing.T) {
	c, err := Parse([]byte(`version: 1
prepare:
  run: go mod download
  watch: [go.sum, web]
  secrets: [ZED, KIT_TOKEN]
services:
  web: {run: x, port: 1, public: true, env: {A: "${secrets.API_KEY}", B: "${redis.url}"}}
data:
  postgres:
    version: 17
    extensions: [uuid-ossp, citext]
    migrate: make migrate
    seed: ./seed.sh
  redis: {}
  minio: {seed: testdata/files}
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Image != "" || c.Prepare == nil || len(c.Prepare.Run) != 1 || c.Prepare.Run[0] != "go mod download" ||
		strings.Join(c.Prepare.Watch, ",") != "go.sum,web" || strings.Join(c.Prepare.Secrets, ",") != "KIT_TOKEN,ZED" {
		t.Fatalf("prepare: %+v image %q", c.Prepare, c.Image)
	}
	pg := c.Data.Postgres
	if pg == nil || pg.Version != 17 || strings.Join(pg.Extensions, ",") != "citext,uuid-ossp" || pg.Migrate != "make migrate" ||
		pg.SeedRun != "./seed.sh" || pg.SeedFiles != nil || pg.Watch != nil {
		t.Fatalf("postgres: %+v", pg)
	}
	if c.Data.Redis == nil || c.Data.Redis.Version != 7 || c.Data.MinIO == nil || c.Data.MinIO.Seed != "testdata/files" {
		t.Fatalf("data: %+v %+v", c.Data.Redis, c.Data.MinIO)
	}
	if got := strings.Join(c.SecretNames(), ","); got != "API_KEY,KIT_TOKEN,ZED" {
		t.Fatalf("secret names %q", got)
	}

	c, err = Parse([]byte("version: 1\nservices: {web: {run: x, port: 1, public: true}}\ndata: {}\n"))
	if err != nil || c.Data.Postgres != nil || c.Data.Redis != nil || c.Data.MinIO != nil || c.Prepare != nil {
		t.Fatalf("empty data: %+v %v", c, err)
	}
}

func TestParseOneBErrors(t *testing.T) {
	const head = "version: 1\nservices:\n  web:\n    run: x\n    port: 1\n    public: true\n"
	env := func(ref string) string { return head + "    env:\n      A: ${" + ref + "}\n" }
	cases := []struct{ name, body, want string }{
		{"prepare not a mapping", head + "prepare: [x]\n", "preview.yml:7: prepare: must be a mapping"},
		{"prepare no run", head + "prepare:\n  watch: [a]\n", "preview.yml:7: prepare.run: is required"},
		{"prepare run empty list", head + "prepare:\n  run: []\n", "prepare.run: must hold 1 to 20 commands, got 0"},
		{"prepare run too many", head + "prepare:\n  run: [" + strings.Repeat("x, ", 20) + "x]\n", "got 21"},
		{"prepare run blank", head + "prepare:\n  run: [\"  \"]\n", "prepare.run: must not be empty"},
		{"prepare run long", head + "prepare:\n  run: " + strings.Repeat("x", 8193) + "\n", "at most 8192 characters"},
		{"prepare run nul", head + "prepare:\n  run: \"a\\0b\"\n", "NUL"},
		{"prepare run map item", head + "prepare:\n  run: [{a: b}]\n", "list items must be text values"},
		{"prepare unknown", head + "prepare:\n  run: x\n  cache: y\n", `preview.yml:9: unknown key "prepare.cache"`},
		{"watch dotdot", head + "prepare:\n  run: x\n  watch: [../x]\n", `prepare.watch: "../x" must not contain ".."`},
		{"watch root", head + "prepare:\n  run: x\n  watch: [.]\n", "not the root"},
		{"watch absolute", head + "prepare:\n  run: x\n  watch: [/etc]\n", "must be relative"},
		{"watch backslash", head + "prepare:\n  run: x\n  watch: ['a\\b']\n", `not "\"`},
		{"watch text", head + "prepare:\n  run: x\n  watch: go.sum\n", "prepare.watch: must be a list"},
		{"watch too many", head + "prepare:\n  run: x\n  watch: [" + strings.Repeat("a, ", 50) + "a]\n", "must list 1 to 50 paths, got 51"},
		{"secret bad name", head + "prepare:\n  run: x\n  secrets: [lower]\n", `prepare.secrets: "lower" is not a valid secret name`},
		{"private repo bad", head + "prepare:\n  run: x\n  private_repos: [kit]\n", `prepare.private_repos: "kit" is not a repo`},
		{"private repo url", head + "prepare:\n  run: x\n  private_repos: [acme/kit.git]\n", `"acme/kit.git" is not a repo`},
		{"private repo twice", head + "prepare:\n  run: x\n  private_repos: [acme/kit, Acme/Kit]\n", `"Acme/Kit" is listed twice`},
		{"private repos too many", head + "prepare:\n  run: x\n  private_repos: [" + strings.Repeat("a/b, ", 10) + "a/b]\n", "at most 10 repos, got 11"},
		{"secret twice", head + "prepare:\n  run: x\n  secrets: [A, A]\n", `"A" is listed twice`},
		{"secrets too many", head + "prepare:\n  run: x\n  secrets: [" + strings.Repeat("A, ", 20) + "A]\n", "at most 20 secrets, got 21"},

		{"data unknown", head + "data:\n  mysql: {}\n", `preview.yml:8: unknown key "data.mysql"`},
		{"postgres no version", head + "data:\n  postgres: {}\n", "data.postgres.version: is required"},
		{"postgres old", head + "data:\n  postgres: {version: 12}\n", "must be between 13 and 18, got 12"},
		{"postgres new", head + "data:\n  postgres: {version: 19}\n", "got 19"},
		{"postgres settings", head + "data:\n  postgres:\n    version: 16\n    settings: {a: b}\n", `preview.yml:10: "data.postgres.settings" is not supported yet`},
		{"extension refused", head + "data:\n  postgres: {version: 16, extensions: [dblink]}\n", `"dblink" is not an allowed extension; allowed: btree_gin`},
		{"extension plpython", head + "data:\n  postgres: {version: 16, extensions: [plpython3u]}\n", "not an allowed extension"},
		{"extension twice", head + "data:\n  postgres: {version: 16, extensions: [citext, citext]}\n", "listed twice"},
		{"seed not sql", head + "data:\n  postgres: {version: 16, seed: [a.txt]}\n", `"a.txt" must be a .sql file`},
		{"seed outside", head + "data:\n  postgres: {version: 16, seed: [../a.sql]}\n", `must not contain ".."`},
		{"seed empty list", head + "data:\n  postgres: {version: 16, seed: []}\n", "must list 1 to 50 paths, got 0"},
		{"migrate blank", head + "data:\n  postgres: {version: 16, migrate: \"\"}\n", "data.postgres.migrate: must not be empty"},
		{"pg watch outside", head + "data:\n  postgres: {version: 16, watch: [/x]}\n", "must be relative"},
		{"redis version", head + "data:\n  redis: {version: 5}\n", "data.redis.version: must be 6 or 7, got 5"},
		{"redis prefix", head + "data:\n  redis: {prefix_env: P}\n", `"data.redis.prefix_env" is not supported yet`},
		{"redis null", head + "data:\n  redis:\n", "data.redis: must be a mapping"},
		{"minio seed outside", head + "data:\n  minio: {seed: ../x}\n", `data.minio.seed: must not contain ".."`},
		{"minio seed root", head + "data:\n  minio: {seed: .}\n", "not the root"},
		{"minio unknown", head + "data:\n  minio: {public: true}\n", `unknown key "data.minio.public"`},
		{"service named redis", "version: 1\nservices:\n  web: {run: x, port: 1, public: true}\n  redis: {run: x, port: 2}\ndata: {redis: {}}\n",
			"preview.yml:4: services.redis: the name redis is taken by data.redis"},

		{"postgres ref without data", env("postgres.url"), "preview.yml:8: services.web.env.A: ${postgres.url} has no value: it needs data.postgres"},
		{"redis ref without data", env("redis.host"), "${redis.host} has no value: it needs data.redis"},
		{"minio ref without data", env("minio.bucket"), "${minio.bucket} has no value: it needs data.minio"},
		{"secret ref bad name", env("secrets.lower"), "preview.yml:8: services.web.env.A: ${secrets.lower}: secret names are"},
		{"unknown lists all forms", env("nope"), "secrets.<NAME>"},
		{"too many secret names", head + "    env:\n" + manySecrets(101), "names 101 project secrets; at most 100"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse([]byte(tc.body))
			if err == nil {
				t.Fatalf("no error, got %+v", c)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q\nwant it to contain %q", err, tc.want)
			}
			for _, line := range strings.Split(err.Error(), "\n") {
				if !strings.HasPrefix(line, "preview.yml:") {
					t.Errorf("error line %q has no location", line)
				}
			}
		})
	}
}

func manySecrets(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("      S" + strconv.Itoa(i) + ": ${secrets.S" + strconv.Itoa(i) + "}\n")
	}
	return b.String()
}

func TestEnvDataAndSecrets(t *testing.T) {
	c := &Config{Services: []Service{{Name: "api", Port: 8090, Env: map[string]string{
		"DB": "${postgres.url}", "PGPORT": "${postgres.port}", "PGUSER": "${postgres.user}",
		"R": "${redis.url}", "RH": "${redis.host}:${redis.port}",
		"M": "${minio.endpoint}", "MU": "${minio.url}", "MB": "${minio.bucket}", "MA": "${minio.access_key}", "MS": "${minio.secret_key}",
		"K": "${secrets.KIT}",
	}}, {Name: "web", Port: 3000, Env: map[string]string{}}}}
	v := Values{
		Postgres: &PostgresValues{Host: "postgres.shiplog-data", Port: 5432, User: "sl_u", Password: "p@ss/word", Database: "sl_u"},
		Redis:    &RedisValues{Host: "redis", Port: 6379},
		MinIO:    &MinIOValues{Endpoint: "minio:9000", Bucket: "b", AccessKey: "ak", SecretKey: "sk"},
		Secrets:  map[string]string{"KIT": "kit-value", "OTHER": "not given"},
	}
	env, err := c.Env(v)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"DB": "postgres://sl_u:p%40ss%2Fword@postgres.shiplog-data:5432/sl_u?sslmode=disable", "PGPORT": "5432", "PGUSER": "sl_u",
		"R": "redis://redis:6379/0", "RH": "redis:6379",
		"M": "minio:9000", "MU": "http://minio:9000", "MB": "b", "MA": "ak", "MS": "sk",
		"K": "kit-value",
	}
	for k, w := range want {
		if env["api"][k] != w {
			t.Errorf("%s = %q, want %q", k, env["api"][k], w)
		}
	}
	if len(env["api"]) != len(want) || len(env["web"]) != 0 {
		t.Errorf("extra values given: %v", env)
	}

	for name, tc := range map[string]struct {
		raw  string
		v    Values
		want string
	}{
		"missing secret":    {"${secrets.GONE}", v, "service api: env X: ${secrets.GONE}: the project has no secret GONE"},
		"nil secrets":       {"${secrets.KIT}", Values{}, "service api: env X: ${secrets.KIT}: the project has no secret KIT"},
		"bad secret name":   {"${secrets.kit}", v, "secret names are"},
		"no postgres":       {"${postgres.password}", Values{}, "service api: env X: ${postgres.password} has no value: it needs data.postgres"},
		"no redis":          {"${redis.url}", Values{}, "service api: env X: ${redis.url} has no value"},
		"no minio":          {"${minio.secret_key}", Values{}, "service api: env X: ${minio.secret_key} has no value"},
		"unknown minio ref": {"${minio.region}", v, "unknown value ${minio.region}"},
	} {
		c := &Config{Services: []Service{{Name: "api", Port: 1, Env: map[string]string{"X": tc.raw}}}}
		if _, err := c.Env(tc.v); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestMindForgeExample(t *testing.T) {
	body, err := os.ReadFile("../../../../docs/tasks/examples/mindforge.preview.yml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	if c.Image != "" || c.Prepare == nil || len(c.Prepare.Run) != 3 ||
		strings.Join(c.Prepare.Watch, ",") != "backend/go.sum,frontend/bun.lock" {
		t.Fatalf("image %q prepare %+v", c.Image, c.Prepare)
	}
	if len(c.Services) != 2 || c.Services[0].Name != "backend" || c.Services[0].Port != 8090 || c.Services[0].Public ||
		c.Services[0].ReadyTimeout != 180*time.Second || c.Services[1].Name != "frontend" || !c.Services[1].Public {
		t.Fatalf("services %+v", c.Services)
	}
	pg := c.Data.Postgres
	if pg == nil || pg.Version != 17 || strings.Join(pg.Extensions, ",") != "btree_gist,citext,pg_stat_statements,pg_trgm,pgcrypto" ||
		pg.Migrate == "" || strings.Join(pg.SeedFiles, ",") != "backend/db/fixtures/dev_seed.sql" || strings.Join(pg.Watch, ",") != "backend/db" {
		t.Fatalf("postgres %+v", pg)
	}
	if c.Data.Redis == nil || c.Data.Redis.Version != 7 || c.Data.MinIO == nil || c.Data.MinIO.Seed != "" {
		t.Fatalf("redis %+v minio %+v", c.Data.Redis, c.Data.MinIO)
	}
	if got := strings.Join(c.SecretNames(), ","); got != "" || strings.Join(c.Prepare.PrivateRepos, ",") != "nayanjaiswal1/kit" {
		t.Fatalf("secret names %q", got)
	}
	env, err := c.Env(Values{
		PreviewURL: "https://1-mf-x.p.example.com", PreviewHost: "1-mf-x", Key: bytes.Repeat([]byte{3}, 32),
		Postgres: &PostgresValues{Host: "h", Port: 5432, User: "u", Password: "p", Database: "d"},
		Redis:    &RedisValues{Host: "redis", Port: 6379},
		MinIO:    &MinIOValues{Endpoint: "minio:9000", Bucket: "b", AccessKey: "a", SecretKey: "s"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if env["backend"]["DATABASE_URL"] != "postgres://u:p@h:5432/d?sslmode=disable" || env["frontend"]["BACKEND_URL"] != "http://backend:8090" {
		t.Fatalf("env %v", env)
	}
}
