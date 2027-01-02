package config

import (
	"bytes"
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
		{"prepare", svc("") + "prepare:\n  run: [x]\n", `preview.yml:8: "prepare" is not supported yet`},
		{"data", svc("") + "data: {}\n", `"data" is not supported yet`},
		{"checks", svc("") + "checks: {}\n", `"checks" is not supported yet`},
		{"types", svc("") + "types: {}\n", `"types" is not supported yet`},
		{"service image", svc("    image: go:1\n"), `preview.yml:8: "services.web.image" is not supported yet`},

		{"version missing", "image: node\nservices: {web: {run: x, port: 1, public: true}}\n", "version: is required"},
		{"version 2", "version: 2\nimage: node\nservices: {web: {run: x, port: 1, public: true}}\n", "preview.yml:1: version: must be 1, got 2"},
		{"version text", "version: one\nimage: node\nservices: {web: {run: x, port: 1, public: true}}\n", "version: must be a whole number"},
		{"image missing", "version: 1\nservices: {web: {run: x, port: 1, public: true}}\n", "image: is required"},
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
		{"env unknown ref", svc("    env:\n      A: ${secrets.X}\n"), "preview.yml:9: services.web.env.A: unknown value ${secrets.X}"},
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

func TestRandomIsStablePerKey(t *testing.T) {
	c := &Config{Services: []Service{{Name: "web", Port: 1, Env: map[string]string{"S": "${random.s}"}}}}
	a, _ := c.Env(Values{Key: bytes.Repeat([]byte{1}, 32)})
	b, _ := c.Env(Values{Key: bytes.Repeat([]byte{1}, 32)})
	d, _ := c.Env(Values{Key: bytes.Repeat([]byte{2}, 32)})
	if a["web"]["S"] != b["web"]["S"] || a["web"]["S"] == d["web"]["S"] || len(a["web"]["S"]) != 64 {
		t.Errorf("a=%q b=%q d=%q", a["web"]["S"], b["web"]["S"], d["web"]["S"])
	}
}
