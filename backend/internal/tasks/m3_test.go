package tasks

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

func ptr[T any](v T) *T { return &v }

var uiOnly = plan.Partial{Type: ptr(runnerapi.TypeUI)}

func (e *env) createWith(t *testing.T, cur workspaces.Current, user string, settings plan.Partial) string {
	t.Helper()
	id, err := e.s.Create(e.ctx, cur, user, CreateInput{Project: "app", Repo: "acme/app", Ref: "main", Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) pollWith(t *testing.T, c caller, req runnerapi.PollRequest) runnerapi.PollResponse {
	t.Helper()
	req.PreviewURL = "https://{host}.p.example.com"
	resp, err := e.s.Poll(e.ctx, c, req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (e *env) detail(t *testing.T, id string) Detail {
	t.Helper()
	d, err := e.s.Get(e.ctx, e.owner, e.alice, id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// withDefaultBranch records main as acme/app's default branch, as a sync does.
func (e *env) withDefaultBranch(t *testing.T) {
	dbtest.Exec(t, e.pool, `UPDATE repos SET default_branch = 'main'`)
}

func (e *env) setLimits(t *testing.T, userID string, l Limits) {
	t.Helper()
	if err := e.s.SetLimits(e.ctx, e.owner, e.alice, LimitsInput{UserID: userID, Limits: l}); err != nil {
		t.Fatal(err)
	}
}

func ids(tasks []runnerapi.Task) map[string]runnerapi.Task {
	out := map[string]runnerapi.Task{}
	for _, t := range tasks {
		out[t.ID] = t
	}
	return out
}

func TestCreateSettings(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	id := e.createWith(t, e.owner, e.alice, plan.Partial{MemoryMiB: ptr(2048), DiskMiB: ptr(99999),
		Env: map[string]string{"FEATURE": "on"}, Data: &plan.PartialData{Postgres: ptr("container")}})
	d := e.detail(t, id)
	if d.Kind != "task" || d.Type != "full" || d.MemoryMiB != 2048 || d.Settings.MemoryMiB != 2048 || d.Settings.DiskMiB != 20480 ||
		d.Settings.Env["FEATURE"] != "on" || d.Settings.Data.Postgres != "container" || d.Settings.Data.Redis != "auto" {
		t.Fatalf("settings: %+v %+v", d.Summary, d.Settings)
	}
	if d.Sources["memory_mib"] != plan.SourceTask || d.Sources["disk_mib"] != plan.SourceCeiling || d.Sources["type"] != plan.SourceBuiltIn ||
		d.Sources["env.FEATURE"] != plan.SourceTask {
		t.Fatalf("sources: %v", d.Sources)
	}
	if d.Choices == nil || len(d.Choices) != 0 || d.Resources == nil || d.Backend != nil || d.UITasks != 0 {
		t.Fatalf("fresh m3 detail: %+v", d)
	}
	if got := e.pollWith(t, mustRunner(t, e), runnerapi.PollRequest{MaxTasks: 1}); len(got.Tasks) != 1 ||
		got.Tasks[0].Settings.MemoryMiB != 2048 || got.Tasks[0].Kind != "task" || got.Tasks[0].Settings.Env == nil {
		t.Fatalf("poll settings: %+v", got.Tasks)
	}

	for field, p := range map[string]plan.Partial{
		"settings.type":          {Type: ptr("backend")},
		"settings.memory_mib":    {MemoryMiB: ptr(10)},
		"settings.env.SHIPLOG_X": {Env: map[string]string{"SHIPLOG_X": "1"}},
		"settings.data.redis":    {Data: &plan.PartialData{Redis: ptr("shared")}},
	} {
		_, err := e.s.Create(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main", Settings: p})
		var fe *plan.FieldError
		if !errors.As(err, &fe) || fe.Field != field {
			t.Errorf("%s: err = %v", field, err)
		}
		rec := httptest.NewRecorder()
		writeErr(rec, err)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"`+field+`"`) {
			t.Errorf("%s: answer %d %s", field, rec.Code, rec.Body)
		}
	}
	// The JSON layer refuses unknown settings before anything else.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"project":"app","repo":"acme/app","ref":"main","settings":{"typo":1}}`))
	if _, ok := e.s.decodeCreate(rec, req, true); ok || rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"settings"`) {
		t.Fatalf("unknown setting: %d %s", rec.Code, rec.Body)
	}
	// A UI-only task needs the repo's default branch.
	_, err := e.s.Create(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main", Settings: uiOnly})
	rec = httptest.NewRecorder()
	writeErr(rec, err)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "default branch") {
		t.Fatalf("ui without default branch: %v %s", err, rec.Body)
	}
}

// mustRunner returns the team's first runner.
func mustRunner(t *testing.T, e *env) caller {
	t.Helper()
	var c caller
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text, workspace_id::text, instance FROM runners WHERE workspace_id = $1 ORDER BY created_at LIMIT 1`,
		e.team).Scan(&c.ID, &c.WorkspaceID, &c.Instance); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestQueueLimit(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	e.setLimits(t, "", Limits{MaxQueued: ptr(2)})
	e.create(t, e.owner, e.alice, "")
	e.create(t, e.owner, e.alice, "")
	_, err := e.s.Create(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main"})
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("third queued: %v", err)
	}
	rec := httptest.NewRecorder()
	writeErr(rec, err)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"queue_full"`) || !strings.Contains(rec.Body.String(), "You have 2 tasks waiting.") {
		t.Fatalf("queue full answer: %d %s", rec.Code, rec.Body)
	}
	// A person row replaces the workspace default; claimed tasks do not count.
	e.setLimits(t, e.alice, Limits{MaxQueued: ptr(3)})
	e.create(t, e.owner, e.alice, "")
	if _, err := e.s.Create(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("person limit: %v", err)
	}
	e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 1})
	e.create(t, e.owner, e.alice, "")
}

func TestSharedBackend(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	e.withDefaultBranch(t)
	ui1 := e.createWith(t, e.owner, e.alice, uiOnly)
	d1 := e.detail(t, ui1)
	if d1.Backend == nil || d1.Type != "ui" {
		t.Fatalf("ui task without backend: %+v", d1)
	}
	backend := d1.Backend.ID
	var kind, title, ref, commit, typ string
	var createdBy *string
	if err := e.pool.QueryRow(e.ctx, `SELECT kind, title, ref, commit_sha, type, created_by::text FROM tasks WHERE id = $1`, backend).
		Scan(&kind, &title, &ref, &commit, &typ, &createdBy); err != nil {
		t.Fatal(err)
	}
	if kind != "backend" || title != "Shared backend" || ref != "main" || commit != mainSHA || typ != "full" || createdBy != nil {
		t.Fatalf("backend row: %s %s %s %s %s %v", kind, title, ref, commit, typ, createdBy)
	}
	ui2 := e.createWith(t, e.owner, e.alice, uiOnly)
	if d := e.detail(t, ui2); d.Backend == nil || d.Backend.ID != backend {
		t.Fatalf("second ui task did not reuse the backend: %+v", d.Backend)
	}
	if d := e.detail(t, backend); d.UITasks != 2 || d.Kind != "backend" {
		t.Fatalf("backend users: %+v", d)
	}
	err := e.s.Delete(e.ctx, e.owner, e.alice, backend, false)
	rec := httptest.NewRecorder()
	writeErr(rec, err)
	if !errors.Is(err, ErrBackendInUse) || rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"backend_in_use"`) {
		t.Fatalf("delete in use: %v %s", err, rec.Body)
	}
	// Released with its last user, closed at once as no runner claimed it.
	if err := e.s.Delete(e.ctx, e.owner, e.alice, ui1, false); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, backend); d.Desired != "running" {
		t.Fatalf("backend left with a user: %+v", d.Summary)
	}
	if err := e.s.Delete(e.ctx, e.owner, e.alice, ui2, false); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, backend); d.Desired != "deleted" || d.State != "closed" {
		t.Fatalf("backend after last user: %+v", d.Summary)
	}

	// An older backend with users is used; without users it is retired.
	ui3 := e.createWith(t, e.owner, e.alice, uiOnly)
	old := e.detail(t, ui3).Backend.ID
	if old == backend {
		t.Fatal("a deleted backend was reused")
	}
	dbtest.Exec(t, e.pool, `UPDATE tasks SET commit_sha = $2 WHERE id = $1`, old, strings.Repeat("1", 40))
	if got := e.detail(t, e.createWith(t, e.owner, e.alice, uiOnly)).Backend.ID; got != old {
		t.Fatal("an older backend with users was replaced")
	}
	dbtest.Exec(t, e.pool, `UPDATE tasks SET backend_task_id = NULL, settings = jsonb_set(settings, '{type}', '"full"') WHERE backend_task_id = $1`, old)
	fresh := e.detail(t, e.createWith(t, e.owner, e.alice, uiOnly)).Backend.ID
	if fresh == old {
		t.Fatal("an older unused backend was not retired")
	}
	if d := e.detail(t, old); d.Desired != "deleted" || d.State != "closed" {
		t.Fatalf("retired backend: %+v", d.Summary)
	}
}

func TestGrow(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	e.withDefaultBranch(t)
	ui := e.createWith(t, e.owner, e.alice, uiOnly)
	full := e.create(t, e.owner, e.alice, "")
	backend := e.detail(t, ui).Backend.ID
	got := ids(e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 5}).Tasks)
	if len(got) != 3 || got[ui].BackendID != backend || got[backend].Kind != "backend" || got[ui].Settings.Type != "ui" {
		t.Fatalf("claimed: %+v", got)
	}
	if err := e.s.Grow(e.ctx, b, ui, runnerapi.GrowRequest{Path: "api/main.go"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner's grow: %v", err)
	}
	var bad errBadReport
	if err := e.s.Grow(e.ctx, a, ui, runnerapi.GrowRequest{}); !errors.As(err, &bad) {
		t.Fatalf("empty path: %v", err)
	}
	gen := generation(t, e, ui)
	for range 2 { // the second is a no-op
		if err := e.s.Grow(e.ctx, a, ui, runnerapi.GrowRequest{Path: "api/main.go"}); err != nil {
			t.Fatal(err)
		}
	}
	d := e.detail(t, ui)
	grown := 0
	for _, ev := range d.Events {
		if ev.Message == "Became full stack: the agent changed api/main.go" {
			grown++
		}
	}
	if d.Type != "full" || d.Settings.Type != "full" || d.Sources["type"] != plan.SourceAgent || d.Backend != nil || grown != 1 || generation(t, e, ui) <= gen {
		t.Fatalf("after grow: %+v events %d", d, grown)
	}
	if bd := e.detail(t, backend); bd.Desired != "deleted" || bd.State == "closed" {
		t.Fatalf("claimed backend after its last user grew: %+v", bd.Summary)
	}
	if err := e.s.Grow(e.ctx, a, full, runnerapi.GrowRequest{Path: "x"}); err != nil {
		t.Fatalf("grow of a full task: %v", err)
	}
}

func TestFairClaim(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)
	t1 := e.create(t, e.owner, e.alice, "")
	t2 := e.create(t, e.owner, e.alice, "")
	t3 := e.create(t, e.member, e.bob, "")
	if got := ids(e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 1}).Tasks); len(got) != 1 || got[t1].ID == "" {
		t.Fatalf("oldest first: %+v", got)
	}
	// alice holds memory now, so bob's newer task goes before her older one.
	if got := ids(e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 2}).Tasks); len(got) != 2 || got[t3].ID == "" || got[t2].ID != "" {
		t.Fatalf("least memory first: %+v", got)
	}

	// Runner memory: 3 x 1024 in use, a limit of 3500 leaves no room for t2.
	if got := e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 5, MaxMemoryMiB: 3000}); len(got.Tasks) != 2 {
		t.Fatalf("runner memory limit passed: %d tasks", len(got.Tasks))
	}
	// Task memory: a 2048 MiB task never fits a runner of 1024 per task, and waits queued.
	big := e.createWith(t, e.owner, e.alice, plan.Partial{MemoryMiB: ptr(2048)})
	got := ids(e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 10, TaskMemoryMiB: 1024}).Tasks)
	if got[big].ID != "" || got[t2].ID == "" {
		t.Fatalf("task memory limit: %+v", got)
	}
	if d := e.detail(t, big); d.State != "queued" || d.Detail != "" {
		t.Fatalf("task that does not fit: %+v", d.Summary)
	}
	// Workspace limits: t1, t2 and t3 run; bob's next task waits.
	small := runnerapi.PollRequest{MaxTasks: 10, TaskMemoryMiB: 1024}
	tw := e.create(t, e.member, e.bob, "")
	e.setLimits(t, "", Limits{MaxRunning: ptr(3)})
	if got := ids(e.pollWith(t, a, small).Tasks); len(got) != 3 || got[tw].ID != "" {
		t.Fatalf("workspace max_running passed: %+v", got)
	}
	e.setLimits(t, "", Limits{MaxMemoryMiB: ptr(3*1024 + 512)})
	if got := ids(e.pollWith(t, a, small).Tasks); len(got) != 3 || got[tw].ID != "" {
		t.Fatalf("workspace memory passed: %+v", got)
	}
	// Person limit: alice may hold 2 running (she has); bob's task still goes.
	e.setLimits(t, "", Limits{})
	e.setLimits(t, e.alice, Limits{MaxRunning: ptr(2)})
	t5 := e.create(t, e.owner, e.alice, "")
	got = ids(e.pollWith(t, a, small).Tasks)
	if got[tw].ID == "" || got[t5].ID != "" || got[big].ID != "" || len(got) != 4 {
		t.Fatalf("person limit: %+v", got)
	}
}

func TestClaimBackendWithItsTask(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	e.withDefaultBranch(t)
	ui1 := e.createWith(t, e.owner, e.alice, uiOnly)
	backend := e.detail(t, ui1).Backend.ID
	// The pair needs two slots.
	if got := e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 1}); len(got.Tasks) != 0 {
		t.Fatalf("ui task claimed without room for its backend: %+v", got.Tasks)
	}
	if got := ids(e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 2}).Tasks); got[ui1].ID == "" || got[backend].ID == "" {
		t.Fatalf("pair not claimed together: %+v", got)
	}
	// Another UI-only task of the same backend goes only to the backend's runner.
	ui2 := e.createWith(t, e.owner, e.alice, uiOnly)
	if got := e.pollWith(t, b, runnerapi.PollRequest{MaxTasks: 10}); len(got.Tasks) != 0 {
		t.Fatalf("other runner claimed a task of a's backend: %+v", got.Tasks)
	}
	if got := ids(e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 3}).Tasks); got[ui2].ID == "" || len(got) != 3 {
		t.Fatalf("backend's runner did not claim: %+v", got)
	}
}

func TestConcurrentClaimsKeepLimits(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	e.setLimits(t, "", Limits{MaxRunning: ptr(3)})
	for range 6 {
		e.create(t, e.owner, e.alice, "")
	}
	var wg sync.WaitGroup
	results := make([]runnerapi.PollResponse, 2)
	for i, c := range []caller{a, b} {
		wg.Go(func() { results[i] = e.pollWith(t, c, runnerapi.PollRequest{MaxTasks: 10}) })
	}
	wg.Wait()
	if n := len(results[0].Tasks) + len(results[1].Tasks); n != 3 {
		t.Fatalf("two concurrent claims took %d tasks, limit 3", n)
	}
}

func TestPollValidation(t *testing.T) {
	base := runnerapi.PollRequest{PreviewURL: "https://{host}.p.example.com"}
	for name, mod := range map[string]func(*runnerapi.PollRequest){
		"memory":        func(r *runnerapi.PollRequest) { r.MaxMemoryMiB = -1 },
		"task memory":   func(r *runnerapi.PollRequest) { r.TaskMemoryMiB = maxMemoryMiB + 1 },
		"major":         func(r *runnerapi.PollRequest) { r.Servers.PostgresMajor = 5 },
		"extension":     func(r *runnerapi.PollRequest) { r.Servers.PostgresExtensions = []string{"Bad-Name"} },
		"leftover kind": func(r *runnerapi.PollRequest) { r.Leftovers = []runnerapi.Leftover{{Kind: "pod", Name: "x"}} },
		"leftover name": func(r *runnerapi.PollRequest) { r.Leftovers = []runnerapi.Leftover{{Kind: "bucket"}} },
		"cache project": func(r *runnerapi.PollRequest) {
			r.Cache = runnerapi.CacheReport{Images: []runnerapi.ProjectImage{}, Pool: []runnerapi.PoolWorkspace{{Project: "x", Commit: mainSHA}}}
		},
		"leftover task": func(r *runnerapi.PollRequest) {
			r.Leftovers = []runnerapi.Leftover{{Kind: "bucket", Name: "x", TaskID: "nope"}}
		},
	} {
		req := base
		mod(&req)
		var bad errBadReport
		if err := validatePoll(req); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
	ok := base
	ok.Servers = runnerapi.Servers{PostgresMajor: 17, PostgresExtensions: []string{"vector", "pg_trgm"}}
	ok.Leftovers = []runnerapi.Leftover{{Kind: "namespace", Name: "sl-x-1", TaskID: "0b4f5f3e-1111-4a2b-9c3d-123456789abc"}}
	if err := validatePoll(ok); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerReportsStored(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 1, MaxMemoryMiB: 8192, TaskMemoryMiB: 4096,
		Servers:   runnerapi.Servers{PostgresMajor: 17, PostgresExtensions: []string{"vector", "pg_trgm"}, MinIO: true},
		Leftovers: []runnerapi.Leftover{{Kind: "bucket", Name: "sl-x-dead", TaskID: ""}}})
	id := e.create(t, e.owner, e.alice, "")
	e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 1, MaxMemoryMiB: 8192, TaskMemoryMiB: 4096})
	page, err := e.s.ListRunners(e.ctx, e.owner, e.alice, pagination.Params{Limit: 50})
	if err != nil || len(page.Items) != 1 {
		t.Fatal(err)
	}
	r := page.Items[0]
	if r.MaxMemoryMiB != 8192 || r.TaskMemoryMiB != 4096 || r.MemoryInUseMiB != 1024 || r.Servers.PostgresExtensions == nil || r.Leftovers == nil || len(r.Leftovers) != 0 {
		t.Fatalf("runner: %+v", r)
	}

	// Choices and disk are stored; repeating the state for them adds no event.
	disk := 300
	choices := []runnerapi.Choice{{Service: "backend", Mode: "own", Reason: "task type is full stack"}}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "starting", Events: []runnerapi.Event{{Level: "info", Message: "x"}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "starting", Choices: choices, DiskUsedMiB: &disk}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "starting"}); err != nil {
		t.Fatal(err)
	}
	d := e.detail(t, id)
	if len(d.Choices) != 1 || d.Choices[0].Reason != choices[0].Reason || d.DiskUsedMiB != 300 || len(d.Events) != 1 {
		t.Fatalf("stored report: %+v %d %d events", d.Choices, d.DiskUsedMiB, len(d.Events))
	}
	for name, rep := range map[string]runnerapi.StateReport{
		"mode":   {State: "starting", Choices: []runnerapi.Choice{{Service: "postgres", Mode: "magic", Reason: "x"}}},
		"reason": {State: "starting", Choices: []runnerapi.Choice{{Service: "postgres", Mode: "shared"}}},
		"disk":   {State: "starting", DiskUsedMiB: ptr(-1)},
	} {
		var bad errBadReport
		if err := e.s.Report(e.ctx, a, id, rep); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestResources(t *testing.T) {
	e := setup(t)
	a, tokenA := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	id := e.create(t, e.owner, e.alice, "")
	e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 1})
	now := time.Now().Truncate(time.Microsecond)
	ns := func(state string, at time.Time, attempts int) runnerapi.Resource {
		return runnerapi.Resource{Kind: "namespace", Name: "sl-x-1", State: state, At: at, Attempts: attempts, Error: "boom\x00!"}
	}
	report := func(c caller, rs ...runnerapi.Resource) error {
		return e.s.ReportResources(e.ctx, c, id, runnerapi.ResourcesReport{Resources: rs})
	}
	if err := report(a, ns("created", now, 0)); err != nil {
		t.Fatal(err)
	}
	if err := report(a, ns("creating", now.Add(-time.Minute), 0)); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, id); len(d.Resources) != 1 || d.Resources[0].State != "created" || d.Resources[0].Error != "boom!" {
		t.Fatalf("older entry won: %+v", d.Resources)
	}
	// In one report, the newest entry of a key wins whatever its place.
	if err := report(a, ns("deleting", now.Add(2*time.Second), 5), ns("deleting", now.Add(time.Second), 1),
		runnerapi.Resource{Kind: "database", Name: "sl_x_1", State: "creating", Shared: true, At: now}); err != nil {
		t.Fatal(err)
	}
	d := e.detail(t, id)
	if len(d.Resources) != 2 || d.Resources[0].Kind != "database" || !d.Resources[0].Shared ||
		d.Resources[1].Attempts != 5 || !d.Resources[1].Stuck || d.Resources[0].Stuck {
		t.Fatalf("resources: %+v", d.Resources)
	}
	if err := report(b, ns("deleted", now.Add(time.Hour/60), 0)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner's ledger: %v", err)
	}
	for name, r := range map[string]runnerapi.Resource{
		"kind":   {Kind: "pod", Name: "x", State: "created", At: now},
		"state":  {Kind: "bucket", Name: "x", State: "gone", At: now},
		"name":   {Kind: "bucket", Name: strings.Repeat("x", 201), State: "created", At: now},
		"future": {Kind: "bucket", Name: "x", State: "created", At: now.Add(10 * time.Minute)},
		"no at":  {Kind: "bucket", Name: "x", State: "created"},
		"tries":  {Kind: "bucket", Name: "x", State: "created", At: now, Attempts: -1},
	} {
		var bad errBadReport
		if err := report(a, r); !errors.As(err, &bad) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A closed task of the caller still takes its last entries.
	if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "closed"}); err != nil {
		t.Fatal(err)
	}
	if err := report(a, ns("deleted", now.Add(3*time.Second), 0)); err != nil {
		t.Fatalf("flush after closed: %v", err)
	}

	// The routes answer 204 and 400.
	r := chi.NewRouter()
	e.s.RunnerRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	post := func(path, body string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+strings.Replace(path, "{id}", id, 1), bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+tokenA)
		req.Header.Set(runnerapi.VersionHeader, runnerapi.Major)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	at := now.Add(4 * time.Second).UTC().Format(time.RFC3339Nano)
	if code := post(runnerapi.PathResources, `{"resources":[{"kind":"bucket","name":"b","state":"deleted","shared":true,"attempts":0,"error":"","at":"`+at+`"}]}`); code != http.StatusNoContent {
		t.Errorf("resources route: %d", code)
	}
	if code := post(runnerapi.PathResources, `{"resources":[]}`); code != http.StatusBadRequest {
		t.Errorf("empty resources: %d", code)
	}
	if code := post(runnerapi.PathGrow, `{"path":"x"}`); code != http.StatusNotFound {
		t.Errorf("grow of a closed task: %d", code)
	}
}

func TestListFilters(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	e.withDefaultBranch(t)
	full := e.create(t, e.owner, e.alice, "")
	ui := e.createWith(t, e.owner, e.alice, uiOnly)
	backend := e.detail(t, ui).Backend.ID
	withAgent, err := e.s.Create(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main", Message: &MessageInput{Body: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.Delete(e.ctx, e.owner, e.alice, full, false); err != nil {
		t.Fatal(err)
	}
	all := pagination.Params{Limit: 50}
	list := func(f ListFilter) []string {
		t.Helper()
		page, err := e.s.List(e.ctx, e.owner, e.alice, f, all)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range page.Items {
			out = append(out, s.ID)
		}
		return out
	}
	same := func(got []string, want ...string) bool {
		if len(got) != len(want) {
			return false
		}
		m := map[string]bool{}
		for _, g := range got {
			m[g] = true
		}
		for _, w := range want {
			if !m[w] {
				return false
			}
		}
		return true
	}
	for name, c := range map[string]struct {
		f    ListFilter
		want []string
	}{
		"backend":    {ListFilter{Type: "backend"}, []string{backend}},
		"ui":         {ListFilter{Type: "ui"}, []string{ui}},
		"full":       {ListFilter{Type: "full"}, []string{full, withAgent}},
		"claude":     {ListFilter{Agent: "claude"}, []string{withAgent}},
		"no agent":   {ListFilter{Agent: "none", State: "open"}, []string{ui, backend}},
		"closed":     {ListFilter{State: "closed"}, []string{full}},
		"queued":     {ListFilter{State: "queued", Type: "full"}, []string{withAgent}},
		"project":    {ListFilter{Project: "app", Type: "ui"}, []string{ui}},
		"no project": {ListFilter{Project: "zzz"}, nil},
		"no filter":  {ListFilter{}, []string{full, ui, backend, withAgent}},
	} {
		if got := list(c.f); !same(got, c.want...) {
			t.Errorf("%s: got %v want %v", name, got, c.want)
		}
	}
	if page, _ := e.s.List(e.ctx, e.owner, e.alice, ListFilter{Type: "ui"}, all); page.Items[0].Type != "ui" || page.Items[0].Kind != "task" || page.Items[0].MemoryMiB != 1024 {
		t.Errorf("summary fields: %+v", page.Items[0])
	}
	for q, field := range map[string]string{"state=gone": "state", "type=web": "type", "agent=gpt": "agent", "state=sleeping": "state", "project=Bad_Slug!": "project"} {
		req := httptest.NewRequest(http.MethodGet, "/api/tasks?"+q, nil)
		if _, fields := parseListFilter(req.URL.Query()); fields[field] == "" {
			t.Errorf("%s: no field error", q)
		}
	}
}

func TestTaskLimits(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	other := workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}
	if err := e.s.SetLimits(e.ctx, e.member, e.bob, LimitsInput{Limits: Limits{MaxRunning: ptr(1)}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member writes limits: %v", err)
	}
	if err := e.s.DeletePersonLimits(e.ctx, e.member, e.alice); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member deletes limits: %v", err)
	}
	err := e.s.SetLimits(e.ctx, e.owner, e.alice, LimitsInput{UserID: e.carol, Limits: Limits{MaxRunning: ptr(1)}})
	rec := httptest.NewRecorder()
	writeErr(rec, err)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"user_id"`) {
		t.Fatalf("limits for a non-member: %v %s", err, rec.Body)
	}
	e.setLimits(t, "", Limits{MaxRunning: ptr(5), MaxQueued: ptr(7)})
	e.setLimits(t, "", Limits{MaxRunning: ptr(6), MaxQueued: ptr(7)}) // upsert, not a second row
	e.setLimits(t, e.bob, Limits{MaxMemoryMiB: ptr(2048)})
	e.create(t, e.owner, e.alice, "")
	e.create(t, e.owner, e.alice, "")
	e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 1})

	v, err := e.s.TaskLimits(e.ctx, e.member, e.bob)
	if err != nil {
		t.Fatal(err)
	}
	if v.CanEdit || *v.Workspace.MaxRunning != 6 || v.Usage != (Usage{Running: 1, MemoryMiB: 1024, Queued: 1}) ||
		*v.Mine.Limits.MaxMemoryMiB != 2048 || *v.Mine.Limits.MaxQueued != 7 || v.Mine.Limits.MaxRunning != nil || v.Mine.Usage != (Usage{}) ||
		v.Instance.MaxQueued != 20 || v.Instance.DefaultMemoryMiB != 1024 {
		t.Fatalf("view for bob: %+v", v)
	}
	if v, _ := e.s.TaskLimits(e.ctx, e.owner, e.alice); !v.CanEdit || v.Mine.Usage != (Usage{Running: 1, MemoryMiB: 1024, Queued: 1}) {
		t.Fatalf("view for alice: %+v", v)
	}
	page, err := e.s.PeopleLimits(e.ctx, e.team, pagination.Params{Limit: 50})
	if err != nil || len(page.Items) != 1 || page.Items[0].User.Login != "bob" || *page.Items[0].Limits.MaxMemoryMiB != 2048 {
		t.Fatalf("people: %+v %v", page, err)
	}
	// Another workspace sees none of it.
	if v, _ := e.s.TaskLimits(e.ctx, other, e.carol); v.Workspace.MaxRunning != nil || v.Usage != (Usage{}) || *v.Mine.Limits.MaxQueued != 20 {
		t.Fatalf("other workspace: %+v", v)
	}
	if page, err := e.s.PeopleLimits(e.ctx, e.other, pagination.Params{Limit: 50}); err != nil || page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("other people: %+v %v", page, err)
	}
	if err := e.s.DeletePersonLimits(e.ctx, other, e.bob); err != nil {
		t.Fatal(err)
	}
	if page, _ := e.s.PeopleLimits(e.ctx, e.team, pagination.Params{Limit: 50}); len(page.Items) != 1 {
		t.Fatal("another workspace deleted a person's limits")
	}
	if err := e.s.DeletePersonLimits(e.ctx, e.owner, e.bob); err != nil {
		t.Fatal(err)
	}
	if page, _ := e.s.PeopleLimits(e.ctx, e.team, pagination.Params{Limit: 50}); len(page.Items) != 0 {
		t.Fatal("person limits not deleted")
	}
	fields := map[string]string{}
	limitsRangeProblems(Limits{MaxRunning: ptr(1001), MaxMemoryMiB: ptr(-1), MaxQueued: ptr(0)}, fields)
	if len(fields) != 2 || fields["max_running"] == "" || fields["max_memory_mib"] == "" {
		t.Fatalf("range problems: %v", fields)
	}
}

func TestResolve(t *testing.T) {
	e := setup(t)
	in := CreateInput{Project: "app", Repo: "acme/app", Ref: "main"}
	resolve := func(in CreateInput) ResolveResult {
		t.Helper()
		res, err := e.s.Resolve(e.ctx, e.owner, e.alice, in)
		if err != nil {
			t.Fatal(err)
		}
		if res.Problems == nil || res.Choices == nil {
			t.Fatalf("null lists: %+v", res)
		}
		return res
	}
	has := func(res ResolveResult, part string) bool {
		for _, p := range res.Problems {
			if strings.Contains(p, part) {
				return true
			}
		}
		return false
	}
	if res := resolve(in); res.Config.Found || !has(res, "There is no .shiplog/preview.yml at main") || res.Settings.MemoryMiB != 1024 || res.Sources["type"] != "built_in" {
		t.Fatalf("no config: %+v", res)
	}
	e.previewYML = "version: 1\nservices: {web: {run: x, port: 1, public: true}}\ndata:\n  postgres: {version: 17}\n"
	if res := resolve(in); !res.Config.Found || len(res.Config.SHA256) != 64 || res.Config.Approved || !has(res, "No runner") {
		t.Fatalf("no runner: %+v", res)
	}
	a, _ := e.runner(t, e.owner, "a")
	e.pollWith(t, a, runnerapi.PollRequest{Servers: runnerapi.Servers{PostgresMajor: 17, PostgresExtensions: []string{}}})
	if res := resolve(in); len(res.Problems) != 0 || len(res.Choices) != 2 || res.Choices[1].Mode != "shared" {
		t.Fatalf("planned: %+v", res)
	}
	labelled := in
	labelled.Settings = plan.Partial{Labels: &[]string{"gpu"}}
	if res := resolve(labelled); len(res.Problems) != 1 || !has(res, "No runner has all of these labels") {
		t.Fatalf("labels nobody has, said once: %+v", res)
	}
	e.pollWith(t, a, runnerapi.PollRequest{Servers: runnerapi.Servers{PostgresMajor: 18}})
	shared := in
	shared.Settings = plan.Partial{Data: &plan.PartialData{Postgres: ptr("shared")}}
	if res := resolve(shared); len(res.Choices) != 0 || !has(res, "cannot use the shared server") {
		t.Fatalf("impossible choice: %+v", res)
	}
	ui := in
	ui.Settings = uiOnly
	if res := resolve(ui); !has(res, "types.ui") || !has(res, "default branch") {
		t.Fatalf("ui without types.ui: %+v", res)
	}
	e.previewYML = "version: 1\nservices: [\n"
	if res := resolve(in); !has(res, "is not valid") {
		t.Fatalf("invalid config: %+v", res)
	}
	if _, err := e.s.Resolve(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "nope"}); !errors.Is(err, ErrNoRef) {
		t.Fatalf("unknown ref: %v", err)
	}
	bad := in
	bad.Settings = plan.Partial{MemoryMiB: ptr(1)}
	var fe *plan.FieldError
	if _, err := e.s.Resolve(e.ctx, e.owner, e.alice, bad); !errors.As(err, &fe) {
		t.Fatalf("bad setting: %v", err)
	}
}

// A shared backend in a workspace without a GitHub App installation (these
// tests run in user-token mode) downloads its code with its user's token,
// takes no messages and has no public link.
func TestSharedBackendCodeAndLimits(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "r")
	e.withDefaultBranch(t)
	ui := e.createWith(t, e.owner, e.alice, uiOnly)
	backend := e.detail(t, ui).Backend.ID
	e.pollWith(t, a, runnerapi.PollRequest{MaxTasks: 2})

	rc, err := e.s.Code(e.ctx, a, backend)
	if err != nil {
		t.Fatalf("backend code: %v", err)
	}
	body, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(body) != archive {
		t.Fatalf("backend archive: %q %v", body, err)
	}

	dbtest.Exec(t, e.pool, `UPDATE tasks SET state = 'ready' WHERE id IN ($1, $2)`, ui, backend)
	if d := e.detail(t, ui); d.PreviewURL == "" || !d.CanMessage {
		t.Fatalf("ui task: url %q can_message %v", d.PreviewURL, d.CanMessage)
	}
	if d := e.detail(t, backend); d.PreviewURL != "" || d.CanMessage {
		t.Fatalf("backend: url %q can_message %v", d.PreviewURL, d.CanMessage)
	}
	if _, err := e.s.Open(e.ctx, e.owner, e.alice, backend, time.Now()); !errors.Is(err, ErrNotReady) {
		t.Fatalf("open backend: %v", err)
	}
	if _, err := e.s.SendMessage(e.ctx, e.owner, e.alice, backend, MessageInput{Body: "fix the API"}); !errors.Is(err, errNoAgent) {
		t.Fatalf("message backend: %v", err)
	}
	if err := e.s.Stop(e.ctx, e.owner, e.alice, backend); !errors.Is(err, errNoAgent) {
		t.Fatalf("stop backend: %v", err)
	}
	var agent string
	if err := e.pool.QueryRow(e.ctx, `SELECT agent FROM tasks WHERE id = $1`, backend).Scan(&agent); err != nil || agent != "" {
		t.Fatalf("backend agent = %q %v", agent, err)
	}
}
