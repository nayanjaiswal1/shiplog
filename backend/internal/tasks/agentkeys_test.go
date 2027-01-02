package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// fakeAgent refuses keys containing "refused" and cannot be reached for
// keys containing "down". Its name is "claude" unless set.
type fakeAgent struct{ name string }

func (a fakeAgent) Name() string {
	if a.name == "" {
		return "claude"
	}
	return a.name
}
func (fakeAgent) Upstream() coding.Upstream { return coding.Upstream{} }
func (fakeAgent) Command(coding.Turn) (coding.Exec, error) {
	return coding.Exec{}, errors.New("fake agent runs nothing")
}
func (fakeAgent) Parse([]byte) []coding.Event { return nil }
func (fakeAgent) Check(_ context.Context, key string) error {
	switch {
	case strings.Contains(key, "refused"):
		return coding.ErrKeyRefused
	case strings.Contains(key, "down"):
		return errors.New("connection refused")
	}
	return nil
}

func keyValue(tail string) string { return "sk-ant-api03-" + strings.Repeat("x", 12) + tail }

func (e *env) key(t *testing.T, cur workspaces.Current, user, name string, workspace bool, mod func(*KeyInput)) AgentKey {
	t.Helper()
	in := KeyInput{Name: name, Provider: "claude", Workspace: workspace, Value: keyValue(name[:min(4, len(name))])}
	if mod != nil {
		mod(&in)
	}
	k, err := e.s.CreateKey(e.ctx, cur, user, in)
	if err != nil {
		t.Fatalf("create key %s: %v", name, err)
	}
	return k
}

func TestAgentKeysRolesAndScopes(t *testing.T) {
	e := setup(t)
	ws := e.key(t, e.owner, e.alice, "team", true, func(in *KeyInput) {
		in.Limits = AgentKeyLimits{TaskTokens: 1000, Models: []string{"claude-sonnet-4-5"}}
		in.Projects = []string{"app"}
	})
	if ws.Scope != "workspace" || ws.Owner != nil || !ws.CanManage || ws.Last4 != "team" || ws.Limits.TaskTokens != 1000 ||
		len(ws.Projects) != 1 || ws.Projects[0].Slug != "app" || ws.Limits.Models[0] != "claude-sonnet-4-5" {
		t.Fatalf("workspace key: %+v", ws)
	}
	// Members add only personal keys.
	if _, err := e.s.CreateKey(e.ctx, e.member, e.bob, KeyInput{Name: "x", Provider: "claude", Workspace: true, Value: keyValue("abcd")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member adds a workspace key: %v", err)
	}
	bobs := e.key(t, e.member, e.bob, "mine", false, nil)
	alices := e.key(t, e.owner, e.alice, "mine", false, nil) // same name, other owner: fine
	if bobs.Scope != "personal" || bobs.Owner.Login != "bob" || !bobs.CanManage || bobs.Projects != nil || bobs.Limits.Models == nil {
		t.Fatalf("personal key: %+v", bobs)
	}

	for name, c := range map[string]struct {
		cur  workspaces.Current
		user string
		in   KeyInput
		want error
	}{
		"duplicate name": {e.owner, e.alice, KeyInput{Name: "team", Provider: "claude", Workspace: true, Value: keyValue("aaaa")}, errKeyName},
		"refused":        {e.owner, e.alice, KeyInput{Name: "r", Provider: "claude", Value: keyValue("refused")}, keyRefused("claude")},
		"unreachable":    {e.owner, e.alice, KeyInput{Name: "d", Provider: "claude", Value: keyValue("down")}, keyCheckFailed("claude")},
		// bob cannot read acme/app, so he cannot name the project.
		"hidden project": {e.member, e.bob, KeyInput{Name: "p", Provider: "claude", Value: keyValue("pppp"), Projects: []string{"app"}}, fieldError("projects", "No such project.")},
	} {
		if _, err := e.s.CreateKey(e.ctx, c.cur, c.user, c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}

	// bob sees the workspace key (read-only) and his own, not alice's.
	page, err := e.s.ListKeys(e.ctx, e.member, e.bob, pagination.Params{Limit: 50})
	if err != nil || len(page.Items) != 2 || page.Items[0].ID != bobs.ID || page.Items[1].ID != ws.ID || page.Items[1].CanManage {
		t.Fatalf("bob's keys: %+v %v", page.Items, err)
	}
	// The project is hidden from bob, so its list is empty, not null.
	if b, _ := json.Marshal(page.Items[1].Projects); string(b) != "[]" {
		t.Fatalf("hidden projects: %s", b)
	}
	name := "renamed"
	for what, err := range map[string]error{
		"member edits workspace key": func() error {
			_, err := e.s.UpdateKey(e.ctx, e.member, e.bob, ws.ID, KeyPatch{Name: &name})
			return err
		}(),
		"owner edits bob's key": func() error {
			_, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, bobs.ID, KeyPatch{Name: &name})
			return err
		}(),
		"owner deletes bob's key": e.s.DeleteKey(e.ctx, e.owner, e.alice, bobs.ID),
		"member usage": func() error {
			_, err := e.s.KeyUsage(e.ctx, e.member, e.bob, ws.ID, pagination.Params{Limit: 50})
			return err
		}(),
		"other workspace": e.s.DeleteKey(e.ctx, workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}, e.carol, ws.ID),
	} {
		want := ErrNotFound
		if strings.HasPrefix(what, "member") {
			want = ErrForbidden
		}
		if !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", what, err, want)
		}
	}
	if _, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, alices.ID, KeyPatch{Name: &[]string{"team"}[0]}); err != nil {
		t.Fatalf("personal and workspace names are separate: %v", err)
	}
	// 20 keys per scope.
	for i := range maxKeysPerScope - 1 {
		e.key(t, e.member, e.bob, "k"+strings.Repeat("x", i+1), false, nil)
	}
	if _, err := e.s.CreateKey(e.ctx, e.member, e.bob, KeyInput{Name: "one more", Provider: "claude", Value: keyValue("more")}); !errors.Is(err, errTooManyKeys) {
		t.Fatalf("21st key: %v", err)
	}
	var enc string
	if err := e.pool.QueryRow(e.ctx, `SELECT value_enc FROM agent_keys WHERE id = $1`, ws.ID).Scan(&enc); err != nil || strings.Contains(enc, "sk-ant") {
		t.Fatalf("value stored in the clear: %v", err)
	}
}

func keyVersion(t *testing.T, e *env, id string) int64 {
	t.Helper()
	var v int64
	if err := e.pool.QueryRow(e.ctx, `SELECT version FROM agent_keys WHERE id = $1`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAgentKeyWritesBumpVersionAndGenerations(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	k := e.key(t, e.owner, e.alice, "team", true, nil)
	id := e.createWithPrompt(t, e.owner, e.alice, "fix it", "")
	if d, _ := e.s.Get(e.ctx, e.owner, e.alice, id); d.Agent == nil || d.Agent.Key == nil || d.Agent.Key.ID != k.ID {
		t.Fatalf("task key: %+v", d.Agent)
	}
	step := func(what string, change func() error, versionUp, generationUp bool) {
		t.Helper()
		v, g := keyVersion(t, e, k.ID), generation(t, e, id)
		if err := change(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if (keyVersion(t, e, k.ID) > v) != versionUp || (generation(t, e, id) > g) != generationUp {
			t.Errorf("%s: version %d→%d, generation %d→%d", what, v, keyVersion(t, e, k.ID), g, generation(t, e, id))
		}
	}
	yes, no, name := true, false, "renamed"
	step("rename", func() error {
		_, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, k.ID, KeyPatch{Name: &name})
		return err
	}, false, false)
	step("pause", func() error {
		_, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, k.ID, KeyPatch{Paused: &yes})
		return err
	}, false, true)
	if d, _ := e.s.Get(e.ctx, e.owner, e.alice, id); d.Agent.Status != "needs_you" || d.Agent.NeedsYou != "The key renamed is paused." {
		t.Fatalf("paused key status: %+v", d.Agent)
	}
	step("resume", func() error {
		_, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, k.ID, KeyPatch{Paused: &no})
		return err
	}, false, true)
	step("limits", func() error {
		_, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, k.ID, KeyPatch{Limits: &AgentKeyLimits{DayTokens: 5, RequestsPerMinute: 3}})
		return err
	}, true, true)
	step("replace", func() error { _, err := e.s.ReplaceKey(e.ctx, e.owner, e.alice, k.ID, keyValue("newv")); return err }, true, true)
	if _, err := e.s.ReplaceKey(e.ctx, e.owner, e.alice, k.ID, keyValue("refused")); !errors.Is(err, keyRefused("claude")) {
		t.Fatalf("refused replacement: %v", err)
	}
	got, err := e.s.GetKey(e.ctx, e.owner, e.alice, k.ID)
	if err != nil || got.Last4 != "newv" || got.Paused || got.Limits.DayTokens != 5 || got.Limits.TaskTokens != 0 {
		t.Fatalf("after writes: %+v %v", got, err)
	}
	step("projects", func() error {
		_, err := e.s.UpdateKey(e.ctx, e.owner, e.alice, k.ID, KeyPatch{SetProjects: true, Projects: []string{"app"}})
		return err
	}, true, true)
	g := generation(t, e, id)
	if err := e.s.DeleteKey(e.ctx, e.owner, e.alice, k.ID); err != nil {
		t.Fatal(err)
	}
	d, _ := e.s.Get(e.ctx, e.owner, e.alice, id)
	if generation(t, e, id) <= g || d.Agent.Key != nil || d.Agent.Status != "needs_you" {
		t.Fatalf("after delete: generation %d, agent %+v", generation(t, e, id), d.Agent)
	}
}

func TestParseKeyPatch(t *testing.T) {
	decode := func(body string) keyPatchRequest {
		var req keyPatchRequest
		if err := json.Unmarshal([]byte(body), &req); err != nil {
			t.Fatal(err)
		}
		return req
	}
	if in, f := parseKeyPatch(decode(`{"name":" x "}`)); len(f) != 0 || in.SetProjects || *in.Name != "x" {
		t.Fatalf("absent projects: %+v %v", in, f)
	}
	if in, f := parseKeyPatch(decode(`{"projects":null}`)); len(f) != 0 || !in.SetProjects || in.Projects != nil {
		t.Fatalf("null projects: %+v %v", in, f)
	}
	for _, body := range []string{`{"projects":[]}`, `{"projects":["a","a"]}`, `{"projects":"x"}`, `{"name":"  "}`,
		`{"limits":{"task_tokens":-1}}`, `{"limits":{"requests_per_minute":10001}}`, `{"limits":{"models":["a b"]}}`,
		`{"limits":{"models":["m","m"]}}`, `{"limits":{"day_tokens":1000000000001}}`} {
		if _, f := parseKeyPatch(decode(body)); len(f) == 0 {
			t.Errorf("%s accepted", body)
		}
	}
	for v, ok := range map[string]bool{
		keyValue("abcd"): true, "sk-ant-short": false, "sk-xyz-" + strings.Repeat("a", 30): false,
		keyValue("a b"): false, keyValue("é"): false, "sk-ant-" + strings.Repeat("a", 300): false,
	} {
		if (keyValueProblem("claude", v) == "") != ok {
			t.Errorf("keyValueProblem(%q) ok = %v", v, !ok)
		}
	}
}

// Usage pages hide the task from callers who cannot see it.
func TestKeyUsageHidesTasks(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	k := e.key(t, e.member, e.bob, "bobs", false, nil)
	id := e.create(t, e.owner, e.alice, "")
	var msg int64
	dbtest.Exec(t, e.pool, `UPDATE tasks SET agent = 'claude' WHERE id = $1`, id)
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO task_messages (task_id, user_id, body) VALUES ($1, $2, 'x') RETURNING id`, id, e.bob).Scan(&msg); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, e.pool, `INSERT INTO agent_usage (key_id, task_id, user_id, model, day, requests, input_tokens, output_tokens)
		VALUES ($1, $2, $3, 'm', (now() AT TIME ZONE 'UTC')::date, 1, 10, 5), ($1, $2, $3, 'm', '2020-01-01', 1, 1, 1)`, k.ID, id, e.bob)
	page, err := e.s.KeyUsage(e.ctx, e.member, e.bob, k.ID, pagination.Params{Limit: 1})
	if err != nil || len(page.Items) != 1 || page.Items[0].Task != nil || page.Items[0].User.Login != "bob" || page.NextCursor == "" {
		t.Fatalf("usage while acme/app is hidden from bob: %+v %v", page, err)
	}
	next, err := pagination.ParseParams(map[string][]string{"cursor": {page.NextCursor}})
	if err != nil {
		t.Fatal(err)
	}
	if last, err := e.s.KeyUsage(e.ctx, e.member, e.bob, k.ID, next); err != nil || len(last.Items) != 1 || last.Items[0].Day != "2020-01-01" {
		t.Fatalf("second page: %+v %v", last, err)
	}
	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)
	if page, _ := e.s.KeyUsage(e.ctx, e.member, e.bob, k.ID, pagination.Params{Limit: 50}); page.Items[0].Task == nil || page.Items[0].Task.ID != id {
		t.Fatalf("visible task: %+v", page.Items)
	}
	if got, _ := e.s.GetKey(e.ctx, e.member, e.bob, k.ID); got.UsedToday != 15 {
		t.Fatalf("used today = %d", got.UsedToday)
	}
}
