package mcptools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/mcp"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
	"github.com/nayanjaiswal1/shiplog/backend/internal/tasks"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

func toolMsg(t *testing.T, err error) string {
	t.Helper()
	var te *mcp.ToolError
	if !errors.As(err, &te) {
		t.Fatalf("want a tool error, got %v", err)
	}
	return te.Msg
}

func TestCreateInput(t *testing.T) {
	in, err := createInput(json.RawMessage(`{"project":"app","prompt":"fix it","ref":"feat/x","template":"builtin:ui-change","settings":{"type":"ui","rules":["be brief"]},"idempotency_key":"k1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := createInput(json.RawMessage(`{"project":"app","prompt":"x","agent":"codex"}`)); a.Settings.Agent == nil || *a.Settings.Agent != "codex" {
		t.Fatalf("agent not set: %+v", a.Settings)
	}
	if in.Project != "app" || in.Ref != "feat/x" || in.Template != "builtin:ui-change" || in.IdempotencyKey != "k1" ||
		in.Message == nil || in.Message.Body != "fix it" || in.Settings.Type == nil || *in.Settings.Type != "ui" || len(in.Settings.Rules) != 1 {
		t.Fatalf("input = %+v", in)
	}
	for _, c := range []struct{ args, want string }{
		{`{"project":"app","prompt":"x","extra":1}`, "invalid arguments"},
		{`{"prompt":"x"}`, "project must be a slug"},
		{`{"project":"app"}`, "prompt: Write 1 to"},
		{`{"project":"app","prompt":"x","ref":"../../user"}`, "ref: Enter a branch or tag."},
		{`{"project":"app","prompt":"x","repo":"not a repo"}`, "repo: Choose a repo"},
		{`{"project":"app","prompt":"x","template":"mine"}`, "template:"},
		{`{"project":"app","prompt":"x","idempotency_key":"` + strings.Repeat("k", 101) + `"}`, "idempotency_key:"},
		{`{"project":"app","prompt":"x","settings":{"colour":"red"}}`, "settings: "},
		{`{"project":"app","prompt":"x","settings":{"type":"huge"}}`, ""}, // values are checked by Merge in Create
		{`{"project":"app","prompt":"x","agent":"codex"}`, ""},
		{`{"project":"app","prompt":"x","agent":"codex","settings":{"agent":"codex"}}`, ""},
		{`{"project":"app","prompt":"x","agent":"gpt"}`, "agent: Choose claude or codex."},
		{`{"project":"app","prompt":"x","agent":"codex","settings":{"agent":"claude"}}`, "agent: settings.agent names another agent"},
	} {
		_, err := createInput(json.RawMessage(c.args))
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.args, err)
			}
			continue
		}
		if msg := toolMsg(t, err); !strings.HasPrefix(msg, c.want) {
			t.Errorf("%s: %q, want prefix %q", c.args, msg, c.want)
		}
	}
}

func TestFillRepoRef(t *testing.T) {
	one := projects.Project{Repos: []projects.Repo{{FullName: "acme/app", DefaultBranch: "main"}}}
	in := tasks.CreateInput{}
	if err := fillRepoRef(one, &in); err != nil || in.Repo != "acme/app" || in.Ref != "main" {
		t.Fatalf("one repo: %+v %v", in, err)
	}
	in = tasks.CreateInput{Repo: "acme/app", Ref: "dev"}
	if err := fillRepoRef(one, &in); err != nil || in.Ref != "dev" {
		t.Fatalf("ref kept: %+v %v", in, err)
	}
	two := projects.Project{Repos: []projects.Repo{{FullName: "acme/app"}, {FullName: "acme/api", DefaultBranch: "trunk"}}}
	in = tasks.CreateInput{}
	if msg := toolMsg(t, fillRepoRef(two, &in)); !strings.HasPrefix(msg, "repo: ") {
		t.Fatal(msg)
	}
	in = tasks.CreateInput{Repo: "ACME/API"}
	if err := fillRepoRef(two, &in); err != nil || in.Ref != "trunk" {
		t.Fatalf("case-insensitive repo: %+v %v", in, err)
	}
	in = tasks.CreateInput{Repo: "acme/app"}
	if msg := toolMsg(t, fillRepoRef(two, &in)); !strings.HasPrefix(msg, "ref: The repo's default branch") {
		t.Fatal(msg)
	}
	in = tasks.CreateInput{Repo: "acme/web"}
	if msg := toolMsg(t, fillRepoRef(two, &in)); msg != "repo: This repo is not part of the project." {
		t.Fatal(msg)
	}
}

func TestTaskErr(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{tasks.ErrNotFound, "no task t1"},
		{fmt.Errorf("tasks: x: %w", tasks.ErrNoRef), "ref: No such branch or tag on GitHub."},
		{tasks.ErrNoRunner, "This workspace has no runner yet. Add one in Settings → Runners."},
		{tasks.ErrRepoNotInProject, "repo: This repo is not part of the project."},
		{fmt.Errorf("tasks: github client: %w", github.ErrUnauthorized), "GitHub rejected your token. Sign in again."},
		{&plan.FieldError{Field: "settings.memory_mib", Message: "too big"}, "settings.memory_mib: too big"},
	} {
		if msg := toolMsg(t, taskErr(c.err, "t1")); msg != c.want {
			t.Errorf("%v: %q, want %q", c.err, msg, c.want)
		}
	}
	internal := errors.New("db down")
	if err := taskErr(internal, "t1"); err != internal {
		t.Errorf("unknown error became %v", err)
	}
	if taskErr(nil, "") != nil {
		t.Error("nil error")
	}
}

func TestCutUTF8(t *testing.T) {
	if got := cutUTF8("aé", 2); got != "a" {
		t.Errorf("cut inside é: %q", got)
	}
	if got := cutUTF8("abc", 5); got != "abc" {
		t.Errorf("short: %q", got)
	}
}

const mainSHA = "0123456789abcdef0123456789abcdef01234567"

func TestTaskToolsDB(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t, migrations.FS)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "login": "alice"})
		case "/repos/acme/app/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{"object": map[string]any{"sha": mainSHA, "type": "commit"}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gh.Close)
	vault, err := secrets.New(strings.Repeat("k", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	us := users.New(pool, vault, gh.URL)
	ws := workspaces.New(pool, us, nil)
	store := projects.NewStore(pool)
	inst := plan.Instance{MemoryMiB: 1024, MaxMemoryMiB: 8192, DiskMiB: 10240, MaxDiskMiB: 20480, IdleMinutes: 30}
	ts := tasks.New(pool, vault, ws, store, nil, tasks.Options{Instance: inst, MaxQueued: 20})
	alice, err := us.UpsertFromToken(ctx, "tok-alice")
	if err != nil {
		t.Fatal(err)
	}
	team, err := ws.Create(ctx, alice, "team")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, team, manifest.Project{Slug: "app", Name: "App", Repos: []string{"acme/app"}}, false); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, pool, `UPDATE repos SET default_branch = 'main' WHERE full_name = 'acme/app'`)
	dbtest.Exec(t, pool, `INSERT INTO repo_access (user_id, full_name, readable) VALUES ($1, 'acme/app', true)`, alice)

	byName := map[string]mcp.Tool{}
	for _, tool := range Tools(store, nil, ws, nil, ts) {
		byName[tool.Name] = tool
	}
	subject := alice + "/" + team
	call := func(name, args string) (map[string]any, error) {
		out, err := byName[name].Call(ctx, subject, json.RawMessage(args))
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(out)
		var m map[string]any
		return m, json.Unmarshal(b, &m)
	}

	args := `{"project":"app","prompt":"Make the button blue.","settings":{"rules":["Keep it small."]}}`
	if _, err := call("create_task", args); toolMsg(t, err) != "This workspace has no runner yet. Add one in Settings → Runners." {
		t.Fatalf("no runner: %v", err)
	}
	if _, _, err := ts.CreateRunner(ctx, workspaces.Current{ID: team, Role: workspaces.RoleOwner}, alice, tasks.RunnerInput{Name: "r1"}); err != nil {
		t.Fatal(err)
	}
	created, err := call("create_task", args)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 7 || created["state"] != "queued" || created["title"] != "main" {
		t.Fatalf("create_task = %v", created)
	}
	settings, _ := created["settings"].(map[string]any)
	sources, _ := created["sources"].(map[string]any)
	if rules, _ := settings["rules"].([]any); len(rules) != 1 || sources["rules.0"] != plan.SourceTask {
		t.Fatalf("settings %v sources %v", settings, sources)
	}
	id, _ := created["id"].(string)

	if _, err := call("send_task_message", `{"task":"`+id+`","body":"Also the link."}`); err != nil {
		t.Fatal(err)
	}
	st, err := call("task_status", `{"task":"`+id+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "number", "title", "state", "detail", "preview_url", "type", "template", "choices", "messages", "events"} {
		if _, ok := st[k]; !ok {
			t.Errorf("task_status lacks %q: %v", k, st)
		}
	}
	msgs, _ := st["messages"].([]any)
	if st["id"] != id || len(msgs) != 2 {
		t.Fatalf("task_status = %v", st)
	}
	if newest, _ := msgs[0].(map[string]any); newest["body"] != "Also the link." || newest["status"] != "queued" {
		t.Fatalf("newest message = %v", newest)
	}

	missing := "00000000-0000-0000-0000-000000000000"
	if _, err := call("task_status", `{"task":"`+missing+`"}`); toolMsg(t, err) != "no task "+missing {
		t.Fatalf("missing task: %v", err)
	}
	if _, err := call("create_task", `{"project":"app","prompt":"x","ref":"nope"}`); toolMsg(t, err) != "ref: No such branch or tag on GitHub." {
		t.Fatalf("bad ref: %v", err)
	}

	fromTpl, err := call("create_task", `{"project":"app","prompt":"Fix the crash.","template":"builtin:bug-fix"}`)
	if err != nil {
		t.Fatal(err)
	}
	tplID, _ := fromTpl["id"].(string)
	st, err = call("task_status", `{"task":"`+tplID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if tpl, _ := st["template"].(map[string]any); tpl["id"] != "builtin:bug-fix" || tpl["name"] != "Bug fix" {
		t.Fatalf("task_status template = %v", st["template"])
	}
	if _, err := call("create_task", `{"project":"app","prompt":"x","template":"builtin:nope"}`); toolMsg(t, err) != "template: No such template for this project." {
		t.Fatalf("unknown template: %v", err)
	}
}
