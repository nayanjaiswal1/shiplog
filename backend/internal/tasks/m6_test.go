package tasks

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

func TestAgentInfoCoversEveryAgent(t *testing.T) {
	for _, a := range plan.Agents {
		if i := agentInfo[a]; i.label == "" || i.company == "" || i.prefix == "" || i.noKey == "" {
			t.Errorf("agent %s has no agentInfo", a)
		}
	}
}

func TestCodexKeys(t *testing.T) {
	if p := keyValueProblem("codex", "pk-"+strings.Repeat("x", 30)); p != "An OpenAI API key starts with sk-." {
		t.Errorf("codex prefix: %q", p)
	}
	if p := keyValueProblem("codex", "sk-proj-"+strings.Repeat("x", 30)); p != "" {
		t.Errorf("codex key: %q", p)
	}
	if p := keyValueProblem("claude", "sk-proj-"+strings.Repeat("x", 30)); p != "An Anthropic API key starts with sk-ant-." {
		t.Errorf("claude prefix: %q", p)
	}
	// An Anthropic key pasted as OpenAI is refused before it is sent to OpenAI.
	if p := keyValueProblem("codex", "sk-ant-api03-"+strings.Repeat("x", 30)); p != "This is an Anthropic key; choose Claude Code." {
		t.Errorf("anthropic key as codex: %q", p)
	}
	e := setup(t)
	k, err := e.s.CreateKey(e.ctx, e.owner, e.alice, KeyInput{Name: "openai", Provider: "codex", Workspace: true, Value: "sk-proj-" + strings.Repeat("y", 20)})
	if err != nil || k.Provider != "codex" {
		t.Fatalf("codex key: %+v %v", k, err)
	}
	_, err = e.s.CreateKey(e.ctx, e.owner, e.alice, KeyInput{Name: "bad", Provider: "codex", Value: "sk-proj-refused-" + strings.Repeat("y", 20)})
	if msg, _ := UserMessage(err); msg != "value: OpenAI refused this key." {
		t.Fatalf("refused codex key: %v", err)
	}
}

func TestAgentSwitch(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	id := e.agentTask(t, a)
	if err := e.s.ReportWork(e.ctx, a, id, work(headA, "api/a.go", "web/b.ts")); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, e.pool, `UPDATE tasks SET agent_session = 'sess-1' WHERE id = $1`, id)

	// A queued message makes a switch wait.
	if _, err := e.s.SendMessage(e.ctx, e.owner, e.alice, id, MessageInput{Body: "Also the logout."}); err != nil {
		t.Fatal(err)
	}
	_, err := e.s.SendMessage(e.ctx, e.owner, e.alice, id, MessageInput{Body: "Go on", Agent: "codex"})
	if code, c := httpCode(err); code != http.StatusConflict || c != "agent_busy" {
		t.Fatalf("busy switch: %d %q %v", code, c, err)
	}
	if err := e.s.Stop(e.ctx, e.owner, e.alice, id); err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{}
	messageProblems(MessageInput{Body: "x", Agent: "gpt"}, "body", fields)
	if fields["agent"] != "Choose claude or codex." {
		t.Fatalf("agent field: %v", fields)
	}

	// No Codex key yet: the switch happens and the task needs one.
	m, err := e.s.SendMessage(e.ctx, e.owner, e.alice, id, MessageInput{Body: "Go on", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Agent != "codex" {
		t.Fatalf("switch message agent %q", m.Agent)
	}
	d := e.detail(t, id)
	if d.Settings.Agent != "codex" || d.Sources["agent"] != plan.SourceTask || d.AgentName != "codex" ||
		d.Agent.HasSession || d.Agent.Key != nil || d.Agent.NeedsYou != agentInfo["codex"].noKey {
		t.Fatalf("after switch: settings %+v sources %v agent %+v", d.Settings, d.Sources, d.Agent)
	}
	var handover string
	if err := e.pool.QueryRow(e.ctx, `SELECT handover FROM task_messages WHERE id = $1`, m.ID).Scan(&handover); err != nil {
		t.Fatal(err)
	}
	want := "You are taking over this task from Claude Code. Its session cannot move to you, so this is what happened so far.\n\n" +
		"Original request:\nFix the login bug\n\n" +
		"Later messages, oldest first:\n- Also the logout.\n\n" +
		"Last reply of Claude Code:\nFixed the bug.\n\n" +
		"Changed files:\n- api/a.go\n- web/b.ts"
	if handover != want {
		t.Fatalf("handover:\n%s\nwant:\n%s", handover, want)
	}
	task := e.poll(t, a, 1).Tasks[0]
	if task.Agent.Provider != "codex" || task.Agent.Session != "" || len(task.Agent.Messages) != 1 || task.Agent.Messages[0].Handover != want {
		t.Fatalf("poll agent: %+v", task.Agent)
	}
	page, err := e.s.ListMessages(e.ctx, e.owner, e.alice, id, pagination.Params{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var agents []string
	for _, x := range page.Items {
		agents = append(agents, x.Agent)
	}
	if !slices.Equal(agents, []string{"codex", "claude", "claude"}) {
		t.Fatalf("message agents (newest first): %v", agents)
	}

	// The next message picks a Codex key; a message of the same agent
	// carries no handover.
	ck, err := e.s.CreateKey(e.ctx, e.owner, e.alice, KeyInput{Name: "openai", Provider: "codex", Workspace: true, Value: "sk-proj-" + strings.Repeat("y", 20)})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := e.s.SendMessage(e.ctx, e.owner, e.alice, id, MessageInput{Body: "More", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(e.ctx, `SELECT handover FROM task_messages WHERE id = $1`, m2.ID).Scan(&handover); err != nil || handover != "" {
		t.Fatalf("second message handover %q %v", handover, err)
	}
	if ag := e.agent(t, e.owner, e.alice, id); ag.Key == nil || ag.Key.ID != ck.ID {
		t.Fatalf("codex key not chosen: %+v", ag)
	}

	// Another workspace does not see the task.
	if _, err := e.s.SendMessage(e.ctx, e.otherOwner(), e.carol, id, MessageInput{Body: "x", Agent: "claude"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace switch: %v", err)
	}
}

func TestHandoverBounds(t *testing.T) {
	long := strings.Repeat("é", 5000)
	h := handoverParts{prevLabel: "Codex", first: long, reply: long}
	for range 10 {
		h.later = append(h.later, long)
	}
	for range 100 {
		h.changes = append(h.changes, strings.Repeat("p", 200))
	}
	out := h.text()
	if len(out) > runnerapi.MaxHandover || !utf8.ValidString(out) {
		t.Fatalf("handover is %d bytes, valid UTF-8 %v", len(out), utf8.ValidString(out))
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(out[strings.Index(out, "Original request:\n"):], "Original request:\n"), "\n")
	if len(first) > handoverFirst {
		t.Fatalf("original request %d bytes", len(first))
	}
	_, later, _ := strings.Cut(out, "Later messages, oldest first:\n- ")
	if line, _, _ := strings.Cut(later, "\n"); len(line) > handoverLater {
		t.Fatalf("later message %d bytes", len(line))
	}
	if got := (handoverParts{prevLabel: "Claude Code"}).text(); strings.Contains(got, "\n") {
		t.Fatalf("empty sections shown: %q", got)
	}
}

func (e *env) report(t *testing.T, c caller, id string, rep runnerapi.StateReport) {
	t.Helper()
	if err := e.s.Report(e.ctx, c, id, rep); err != nil {
		t.Fatalf("report %+v: %v", rep, err)
	}
}

func (e *env) asleepSince(t *testing.T, id string) *time.Time {
	t.Helper()
	var at *time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT asleep_since FROM tasks WHERE id = $1`, id).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

func TestSleepAndKeep(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)
	dbtest.Exec(t, e.pool, `UPDATE tasks SET pr_number = 3, pr_url = 'https://github.com/acme/app/pull/3', pr_state = 'open' WHERE id = $1`, id)
	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StateReady})
	if jobs := e.queuedJobs(t, jobPRComment); len(jobs) != 1 {
		t.Fatalf("ready queued %v", jobs)
	}
	dbtest.Exec(t, e.pool, `DELETE FROM jobs`)

	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StateAsleep})
	since := e.asleepSince(t, id)
	if since == nil {
		t.Fatal("asleep without asleep_since")
	}
	d := e.detail(t, id)
	if d.State != runnerapi.StateAsleep || d.AsleepSince == nil || d.AskDelete || d.PreviewURL == "" {
		t.Fatalf("asleep detail: %+v", d.Summary)
	}
	if _, err := e.s.Open(e.ctx, e.owner, e.alice, id, time.Now()); err != nil {
		t.Fatalf("open asleep: %v", err)
	}
	if page, _ := e.s.List(e.ctx, e.owner, e.alice, ListFilter{State: "asleep"}, pagination.Params{Limit: 50}); len(page.Items) != 1 || page.Items[0].AsleepSince == nil {
		t.Fatalf("asleep filter: %+v", page.Items)
	}
	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StateAsleep, Detail: runnerapi.WakingDetail})
	if again := e.asleepSince(t, id); again == nil || !again.Equal(*since) {
		t.Fatalf("waking moved asleep_since: %v -> %v", since, again)
	}
	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StateReady})
	if e.asleepSince(t, id) != nil {
		t.Fatal("awake with asleep_since")
	}
	if jobs := e.queuedJobs(t, jobPRComment); len(jobs) != 0 {
		t.Fatalf("sleep and wake queued comments %v", jobs)
	}
	if err := e.s.Keep(e.ctx, e.owner, e.alice, id); !errors.Is(err, errNotAsleep) {
		t.Fatalf("keep while ready: %v", err)
	}
	if code, c := httpCode(errNotAsleep); code != http.StatusConflict || c != "not_asleep" {
		t.Fatalf("not_asleep answer %d %q", code, c)
	}

	// After 14 days the owner is asked; a member who may not delete is not.
	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StateAsleep})
	dbtest.Exec(t, e.pool, `UPDATE tasks SET asleep_since = now() - interval '15 days' WHERE id = $1`, id)
	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)
	if !e.detail(t, id).AskDelete {
		t.Fatal("no ask_delete after 15 days")
	}
	if d, err := e.s.Get(e.ctx, e.member, e.bob, id); err != nil || d.AskDelete {
		t.Fatalf("member asked to delete: %v %v", d.AskDelete, err)
	}
	if err := e.s.Keep(e.ctx, e.member, e.bob, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member keeps: %v", err)
	}
	if err := e.s.Keep(e.ctx, e.otherOwner(), e.carol, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace keeps: %v", err)
	}
	if err := e.s.Keep(e.ctx, e.owner, e.alice, id); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, id); d.AskDelete || d.AsleepSince == nil || time.Since(*d.AsleepSince) > time.Minute {
		t.Fatalf("after keep: %+v", d.Summary)
	}
	if got := commentState(commentTask{state: runnerapi.StateAsleep, desired: runnerapi.DesiredRunning}); got != "live" {
		t.Fatalf("asleep comment state %q", got)
	}
}

func TestNamespaceReport(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)
	var bad errBadReport
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: runnerapi.StatePreparing, Namespace: "Not_A_Name"}); !errors.As(err, &bad) {
		t.Fatalf("bad name: %v", err)
	}
	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StatePreparing, Namespace: "sl-abc-pool1"})
	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StatePreparing, Namespace: "sl-abc-pool1"})
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: runnerapi.StatePreparing, Namespace: "sl-abc-pool2"}); !errors.As(err, &bad) {
		t.Fatalf("second namespace: %v", err)
	}
	if got := e.poll(t, a, 1).Tasks[0].Namespace; got != "sl-abc-pool1" {
		t.Fatalf("poll namespace %q", got)
	}
	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StateStarting})
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: runnerapi.StateStarting, Namespace: "sl-abc-pool1"}); !errors.As(err, &bad) {
		t.Fatalf("namespace after starting: %v", err)
	}
	// A report without one keeps it.
	e.report(t, a, id, runnerapi.StateReport{State: runnerapi.StateReady})
	if got := e.poll(t, a, 1).Tasks[0].Namespace; got != "sl-abc-pool1" {
		t.Fatalf("namespace after ready %q", got)
	}
}

func (e *env) projectID(t *testing.T, workspaceID string) string {
	t.Helper()
	var id string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM projects WHERE workspace_id = $1 AND slug = 'app'`, workspaceID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCloneToken(t *testing.T) {
	e := setup(t)
	fake := e.withGit(t)
	a, token := e.runner(t, e.owner, "a")
	team, other := e.projectID(t, e.team), e.projectID(t, e.other)
	tok, err := e.s.CloneToken(e.ctx, a, runnerapi.CloneTokenRequest{Project: team, Repo: "acme/app"})
	if err != nil || tok.Token == "" || tok.Remote != "https://git.example.com/acme/app.git" || !slices.Equal(fake.Tokens(), []string{"acme/app"}) {
		t.Fatalf("clone token %+v %v", tok, err)
	}
	for name, req := range map[string]runnerapi.CloneTokenRequest{
		"other workspace": {Project: other, Repo: "acme/app"},
		"other repo":      {Project: team, Repo: "acme/web"},
	} {
		if _, err := e.s.CloneToken(e.ctx, a, req); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var bad errBadReport
	if _, err := e.s.CloneToken(e.ctx, a, runnerapi.CloneTokenRequest{Project: "x", Repo: "acme/app"}); !errors.As(err, &bad) {
		t.Errorf("bad project: %v", err)
	}
	// carol's workspace has no App installation.
	o, otoken := e.runner(t, e.otherOwner(), "o")
	if _, err := e.s.CloneToken(e.ctx, o, runnerapi.CloneTokenRequest{Project: other, Repo: "acme/app"}); !errors.Is(err, gitprovider.ErrNoApp) {
		t.Fatalf("no app: %v", err)
	}

	r := chi.NewRouter()
	e.s.RunnerRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	for name, c := range map[string]struct {
		token, body string
		status      int
		contains    string
	}{
		"ok":      {token, `{"project":"` + team + `","repo":"acme/app"}`, 200, `"username":"x-access-token"`},
		"no app":  {otoken, `{"project":"` + other + `","repo":"acme/app"}`, 409, "no_app"},
		"foreign": {otoken, `{"project":"` + team + `","repo":"acme/app"}`, 404, ""},
		"unknown": {token, `{"project":"` + team + `","repo":"acme/app","x":1}`, 400, ""},
	} {
		req, _ := http.NewRequest("POST", srv.URL+runnerapi.PathCloneToken, strings.NewReader(c.body))
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set(runnerapi.VersionHeader, runnerapi.Major)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != c.status || !strings.Contains(string(b), c.contains) {
			t.Errorf("%s: %d %s", name, resp.StatusCode, b)
		}
	}
}

func TestPoolTargetsAndCache(t *testing.T) {
	e := setup(t)
	e.withDefaultBranch(t)
	a, _ := e.runner(t, e.owner, "a")
	e.template(t, e.owner, e.alice, TemplateInput{Name: "def", Project: "app", IsDefault: true, Settings: plan.Partial{IdleMinutes: ptr(60)}})
	team := e.projectID(t, e.team)
	sha := strings.Repeat("c", 64)
	dbtest.Exec(t, e.pool, `INSERT INTO preview_configs (project_id, sha256, body, approved_at) VALUES ($1, $2, 'x', now())`, team, sha)
	dbtest.Exec(t, e.pool, `INSERT INTO preview_configs (project_id, sha256, body) VALUES ($1, $2, 'y')`, team, strings.Repeat("d", 64))

	if pool := e.poll(t, a, 0).Pool; pool == nil || len(pool) != 0 {
		t.Fatalf("pool without tasks: %#v", pool)
	}
	e.agentTask(t, a)
	pool := e.poll(t, a, 5).Pool
	if len(pool) != 1 || pool[0].Project != team || pool[0].Repo != "acme/app" || pool[0].BaseBranch != "main" ||
		!slices.Equal(pool[0].ApprovedConfigs, []string{sha}) || pool[0].Settings.IdleMinutes != 60 || pool[0].Settings.DiskMiB != testInstance.DiskMiB {
		t.Fatalf("pool: %+v", pool)
	}
	// Another runner has none; a day later neither has.
	b, _ := e.runner(t, e.owner, "b")
	if pool := e.poll(t, b, 0).Pool; len(pool) != 0 {
		t.Fatalf("other runner's pool: %+v", pool)
	}
	dbtest.Exec(t, e.pool, `UPDATE tasks SET created_at = now() - interval '25 hours'`)
	if pool := e.poll(t, a, 0).Pool; len(pool) != 0 {
		t.Fatalf("old pool: %+v", pool)
	}

	// The cache is stored on every poll and shown for the project only.
	built := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	cache := runnerapi.CacheReport{
		Images: []runnerapi.ProjectImage{
			{Project: team, Key: "0123456789ab", BuiltAt: built, SizeMiB: 840, Rebuilding: true},
			{Project: e.projectID(t, e.other), Key: "0123456789ab", BuiltAt: built},
		},
		Pool: []runnerapi.PoolWorkspace{{Project: team, Commit: mainSHA, Ready: true}},
	}
	e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 0, Cache: cache})
	pc, err := e.s.PreviewCache(e.ctx, e.owner, e.alice, "app")
	if err != nil {
		t.Fatal(err)
	}
	if len(pc.Images) != 1 || pc.Images[0].Runner.Name != "a" || pc.Images[0].SizeMiB != 840 || !pc.Images[0].Rebuilding ||
		!pc.Images[0].BuiltAt.Equal(built) || len(pc.Pool) != 1 || pc.Pool[0].Commit != mainSHA || !pc.Pool[0].Ready {
		t.Fatalf("preview cache: %+v", pc)
	}
	// carol's workspace sees none of team's runners; bob cannot see the project.
	if pc, err := e.s.PreviewCache(e.ctx, e.otherOwner(), e.carol, "app"); err != nil || pc.Images == nil || len(pc.Images) != 0 || pc.Pool == nil {
		t.Fatalf("other workspace cache: %+v %v", pc, err)
	}
	if _, err := e.s.PreviewCache(e.ctx, e.member, e.bob, "app"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden project: %v", err)
	}
	// A later poll replaces it; a runner from before milestone 6 sends none.
	e.pollWith(t, a, runnerapi.PollRequest{})
	if pc, _ := e.s.PreviewCache(e.ctx, e.owner, e.alice, "app"); len(pc.Images) != 0 || len(pc.Pool) != 0 {
		t.Fatalf("cache not replaced: %+v", pc)
	}
}

func TestIdleMinutesSettings(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	if _, err := e.s.Create(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main",
		Settings: plan.Partial{IdleMinutes: ptr(4)}}); fieldOf(err) != "settings.idle_minutes" {
		t.Fatalf("4 minutes: %v", err)
	}
	id := e.createWith(t, e.owner, e.alice, plan.Partial{IdleMinutes: ptr(45), Agent: ptr("codex")})
	d := e.detail(t, id)
	if d.Settings.IdleMinutes != 45 || d.Sources["idle_minutes"] != plan.SourceTask || d.Settings.Agent != "codex" {
		t.Fatalf("settings %+v sources %v", d.Settings, d.Sources)
	}
	// A task stored before milestone 6 shows the runner's default.
	dbtest.Exec(t, e.pool, `UPDATE tasks SET settings = settings - 'idle_minutes', sources = sources - 'idle_minutes' WHERE id = $1`, id)
	if d := e.detail(t, id); d.Settings.IdleMinutes != runnerapi.DefaultIdleMinutes || d.Sources["idle_minutes"] != plan.SourceBuiltIn {
		t.Fatalf("old task: %d %q", d.Settings.IdleMinutes, d.Sources["idle_minutes"])
	}
}
