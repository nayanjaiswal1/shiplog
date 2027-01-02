package tasks

import (
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// fieldOf is the 422 field of err, "" when it is not a field error.
func fieldOf(err error) string {
	var ae apiError
	if errors.As(err, &ae) {
		return ae.field
	}
	var fe *plan.FieldError
	if errors.As(err, &fe) {
		return fe.Field
	}
	return ""
}

func (e *env) template(t *testing.T, cur workspaces.Current, user string, in TemplateInput) Template {
	t.Helper()
	tp, err := e.s.CreateTemplate(e.ctx, cur, user, in)
	if err != nil {
		t.Fatalf("create template %s: %v", in.Name, err)
	}
	return tp
}

func (e *env) otherOwner() workspaces.Current {
	return workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}
}

// installRunner makes an install runner as alice, an install admin.
func (e *env) installRunner(t *testing.T, name string, labels ...string) caller {
	t.Helper()
	e.s.opts.InstallAdmins = []int64{1} // alice's GitHub id in fakeGitHub
	r, token, err := e.s.CreateRunner(e.ctx, e.owner, e.alice, RunnerInput{Name: name, Shared: true, Labels: labels})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.s.authenticate(e.ctx, token)
	if err != nil || c.ID != r.ID || c.WorkspaceID != "" || !r.Shared {
		t.Fatalf("install runner: %+v %+v %v", r, c, err)
	}
	return c
}

func TestTemplateRights(t *testing.T) {
	e := setup(t)
	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)
	dbtest.Exec(t, e.pool, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, e.team, e.carol)
	carol := workspaces.Current{ID: e.team, Role: workspaces.RoleMember}

	if _, err := e.s.CreateTemplate(e.ctx, e.member, e.bob, TemplateInput{Name: "ws"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member workspace template: %v", err)
	}
	ws := e.template(t, e.owner, e.alice, TemplateInput{Name: "ws"})
	if ws.Project != nil || !ws.CanEdit || ws.CreatedBy == nil || ws.CreatedBy.Login != "alice" {
		t.Fatalf("workspace template: %+v", ws)
	}
	if _, err := e.s.CreateTemplate(e.ctx, e.owner, e.alice, TemplateInput{Name: "d", IsDefault: true}); fieldOf(err) != "is_default" {
		t.Fatalf("default without project: %v", err)
	}
	if _, err := e.s.CreateTemplate(e.ctx, e.owner, e.alice, TemplateInput{Name: "ws"}); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("duplicate: %v", err)
	}
	e.template(t, e.owner, e.alice, TemplateInput{Name: "ws", Project: "app"}) // same name, other place
	if _, err := e.s.CreateTemplate(e.ctx, e.owner, e.alice, TemplateInput{Name: "bad", Settings: plan.Partial{MemoryMiB: ptr(10)}}); fieldOf(err) != "settings.memory_mib" {
		t.Fatalf("bad layer: %v", err)
	}

	// A member makes a project template and edits it; another member cannot.
	mine := e.template(t, e.member, e.bob, TemplateInput{Name: "mine", Project: "app"})
	if !mine.CanEdit || mine.Project == nil || mine.Project.Slug != "app" {
		t.Fatalf("project template: %+v", mine)
	}
	if _, err := e.s.CreateTemplate(e.ctx, e.member, e.bob, TemplateInput{Name: "dd", Project: "app", IsDefault: true}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member default: %v", err)
	}
	if _, err := e.s.UpdateTemplate(e.ctx, e.member, e.bob, mine.ID, TemplatePatch{IsDefault: ptr(true)}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member sets default: %v", err)
	}
	if _, err := e.s.UpdateTemplate(e.ctx, carol, e.carol, mine.ID, TemplatePatch{Name: ptr("x")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other member edits: %v", err)
	}
	if _, err := e.s.UpdateTemplate(e.ctx, e.member, e.bob, ws.ID, TemplatePatch{Name: ptr("x")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member edits workspace template: %v", err)
	}
	if got, err := e.s.UpdateTemplate(e.ctx, e.member, e.bob, mine.ID, TemplatePatch{Name: ptr("renamed"),
		Settings: &plan.Partial{Rules: []string{"r"}}}); err != nil || got.Name != "renamed" || len(got.Settings.Rules) != 1 {
		t.Fatalf("creator edits: %+v %v", got, err)
	}
	if _, err := e.s.UpdateTemplate(e.ctx, e.owner, e.alice, mine.ID, TemplatePatch{Name: ptr("ws")}); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("rename to taken name: %v", err)
	}

	// One default per project.
	d1 := e.template(t, e.owner, e.alice, TemplateInput{Name: "d1", Project: "app", IsDefault: true})
	d2 := e.template(t, e.owner, e.alice, TemplateInput{Name: "d2", Project: "app", IsDefault: true})
	if got, _ := e.s.GetTemplate(e.ctx, e.owner, e.alice, d1.ID); got.IsDefault || !d2.IsDefault {
		t.Fatalf("two defaults: %+v", got)
	}
	if _, err := e.s.UpdateTemplate(e.ctx, e.owner, e.alice, d1.ID, TemplatePatch{IsDefault: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.GetTemplate(e.ctx, e.owner, e.alice, d2.ID); got.IsDefault {
		t.Fatalf("old default kept: %+v", got)
	}

	// Other workspaces see nothing.
	if _, err := e.s.GetTemplate(e.ctx, e.otherOwner(), e.carol, ws.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace get: %v", err)
	}
	if _, err := e.s.UpdateTemplate(e.ctx, e.otherOwner(), e.carol, ws.ID, TemplatePatch{Name: ptr("x")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace edit: %v", err)
	}
	if err := e.s.DeleteTemplate(e.ctx, e.otherOwner(), e.carol, ws.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace delete: %v", err)
	}

	page, err := e.s.ListTemplates(e.ctx, e.member, e.bob, "app", pagination.Params{Limit: 50})
	if err != nil || len(page.Items) != 5 {
		t.Fatalf("list: %d %v", len(page.Items), err)
	}
	if _, err := e.s.ListTemplates(e.ctx, e.member, e.bob, "zzz", pagination.Params{Limit: 50}); !errors.Is(err, ErrNoProject) {
		t.Fatalf("unknown project: %v", err)
	}
	if err := e.s.DeleteTemplate(e.ctx, carol, e.carol, mine.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other member deletes: %v", err)
	}
	if err := e.s.DeleteTemplate(e.ctx, e.member, e.bob, mine.ID); err != nil {
		t.Fatal(err)
	}
}

func TestTemplateMerge(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	def := e.template(t, e.owner, e.alice, TemplateInput{Name: "def", Project: "app", IsDefault: true,
		Settings: plan.Partial{Rules: []string{"project rule"}, MemoryMiB: ptr(2048), PromptBefore: ptr("Before.")}})
	chosen := e.template(t, e.owner, e.alice, TemplateInput{Name: "chosen", Project: "app",
		Settings: plan.Partial{Rules: []string{"template rule"}, MemoryMiB: ptr(3072), PromptAfter: ptr("After.")}})
	in := CreateInput{Project: "app", Repo: "acme/app", Ref: "main", Template: chosen.ID,
		Settings: plan.Partial{Rules: []string{"task rule"}, DiskMiB: ptr(2048)}, Message: &MessageInput{Body: "Do it."}}
	id, err := e.s.Create(e.ctx, e.owner, e.alice, in)
	if err != nil {
		t.Fatal(err)
	}
	d := e.detail(t, id)
	src := d.Sources
	if !slices.Equal(d.Settings.Rules, []string{"project rule", "template rule", "task rule"}) ||
		src["rules.0"] != plan.SourceProject || src["rules.1"] != plan.SourceTemplate || src["rules.2"] != plan.SourceTask ||
		d.Settings.MemoryMiB != 3072 || src["memory_mib"] != plan.SourceTemplate || src["disk_mib"] != plan.SourceTask ||
		src["prompt_before"] != plan.SourceProject || src["prompt_after"] != plan.SourceTemplate {
		t.Fatalf("merged: %+v %v", d.Settings, src)
	}
	if d.Template == nil || d.Template.ID != chosen.ID || d.Template.Name != "chosen" || d.Agent == nil || d.Agent.Provider != "claude" {
		t.Fatalf("template %+v agent %+v", d.Template, d.Agent)
	}
	var body string
	if err := e.pool.QueryRow(e.ctx, `SELECT body FROM task_messages WHERE task_id = $1`, id).Scan(&body); err != nil ||
		body != "Before.\n\nDo it.\n\nAfter." {
		t.Fatalf("first message %q %v", body, err)
	}

	resolve := func(template string) (ResolveResult, error) {
		return e.s.Resolve(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main", Template: template})
	}
	// The default chosen is applied once and not reported again under itself.
	res, err := resolve(def.ID)
	if err != nil || !slices.Equal(res.Settings.Rules, []string{"project rule"}) || res.Sources["rules.0"] != plan.SourceTemplate ||
		res.ProjectDefault != nil || res.Template == nil || res.Template.ID != def.ID {
		t.Fatalf("default chosen: %+v %v", res, err)
	}
	res, err = resolve("builtin:bug-fix")
	if err != nil || res.Template == nil || res.Template.ID != "builtin:bug-fix" || res.Template.Name != "Bug fix" ||
		!slices.Equal(res.Settings.Rules, []string{"project rule", "Write a failing test first, then fix the cause."}) {
		t.Fatalf("built-in: %+v %v", res, err)
	}
	if res, err = resolve(""); err != nil || res.Template != nil || res.ProjectDefault == nil || res.Settings.MemoryMiB != 2048 {
		t.Fatalf("default only: %+v %v", res, err)
	}
	foreign := e.template(t, e.otherOwner(), e.carol, TemplateInput{Name: "theirs"})
	for _, bad := range []string{"builtin:nope", foreign.ID, "x"} {
		if _, err := resolve(bad); fieldOf(err) != "template" {
			t.Errorf("template %q: %v", bad, err)
		}
	}

	long := in
	long.Message = &MessageInput{Body: strings.Repeat("x", coding.MaxPrompt)}
	if _, err := e.s.Create(e.ctx, e.owner, e.alice, long); fieldOf(err) != "prompt" {
		t.Fatalf("too long: %v", err)
	}

	keyed := in
	keyed.IdempotencyKey = "k-template"
	keyedID, err := e.s.Create(e.ctx, e.owner, e.alice, keyed)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.DeleteTemplate(e.ctx, e.owner, e.alice, chosen.ID); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, id); d.Template == nil || d.Template.ID != "" || d.Template.Name != "chosen" {
		t.Fatalf("after delete: %+v", d.Template)
	}
	// A retry with the same key returns the first task, though its template is gone.
	if again, err := e.s.Create(e.ctx, e.owner, e.alice, keyed); err != nil || again != keyedID {
		t.Fatalf("retry after template delete: %q %v, want %q", again, err, keyedID)
	}
	// A stored layer that no longer passes is the user's to fix.
	dbtest.Exec(t, e.pool, `UPDATE task_templates SET settings = '{"idle_minutes": 2}' WHERE id = $1`, def.ID)
	if _, err := e.s.Create(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main"}); fieldOf(err) != "settings.idle_minutes" {
		t.Fatalf("stale default: %v", err)
	}
}

func TestCompare(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	a := e.createWithPrompt(t, e.owner, e.alice, "a", "")
	b := e.createWithPrompt(t, e.owner, e.alice, "b", "")
	var msg int64
	if err := e.pool.QueryRow(e.ctx, `SELECT id FROM task_messages WHERE task_id = $1`, a).Scan(&msg); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, e.pool,
		`INSERT INTO task_agent_events (task_id, message_id, idx, at, kind, body)
		 SELECT $1::uuid, $2::bigint, i, now(), 'file_changed', jsonb_build_object('path', 'f' || lpad(i::text, 4, '0')) FROM generate_series(0, 500) i
		 UNION ALL SELECT $1, $2, 501, now(), 'file_changed', '{"path": "f0000"}'
		 UNION ALL SELECT $1, $2, 502, now(), 'file_changed', '{"path": ""}'
		 UNION ALL SELECT $1, $2, 503, now(), 'raw', '{"path": "f0000"}'`, a, msg)
	dbtest.Exec(t, e.pool, `UPDATE task_messages SET started_at = now() - interval '90.6 seconds', finished_at = now() WHERE id = $1`, msg)
	sa, sb, err := e.s.Compare(e.ctx, e.owner, e.alice, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(sa.Files) != maxCompareFiles || !sa.FilesMore || sa.Files[0] != (ChangedFile{Path: "f0000", Changes: 2}) ||
		sa.AgentSeconds != 90 || sa.Turns != 1 || sa.Task.ID != a {
		t.Fatalf("side a: %d %v %+v %d %d", len(sa.Files), sa.FilesMore, sa.Files[0], sa.AgentSeconds, sa.Turns)
	}
	if sb.Files == nil || len(sb.Files) != 0 || sb.FilesMore || sb.Turns != 0 || sb.Task.ID != b {
		t.Fatalf("side b: %+v", sb)
	}
	if _, _, err := e.s.Compare(e.ctx, e.otherOwner(), e.carol, a, b); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace: %v", err)
	}

	// A task stored before milestone 4 has no agent; it ran the built-in one.
	dbtest.Exec(t, e.pool, `UPDATE tasks SET settings = settings - 'agent', sources = sources - 'agent' WHERE id = $1`, b)
	if _, sb, err := e.s.Compare(e.ctx, e.owner, e.alice, a, b); err != nil || sb.Task.Settings.Agent != plan.Agents[0] ||
		sb.Task.Sources["agent"] != plan.SourceBuiltIn {
		t.Fatalf("pre-m4 task: %q %q %v", sb.Task.Settings.Agent, sb.Task.Sources["agent"], err)
	}
}

func TestInstallRunners(t *testing.T) {
	e := setup(t)
	other := e.otherOwner()
	if _, _, err := e.s.CreateRunner(e.ctx, other, e.carol, RunnerInput{Name: "x", Shared: true}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("not an install admin: %v", err)
	}
	if _, _, err := e.s.CreateRunner(e.ctx, e.owner, e.alice, RunnerInput{Name: "x", Labels: []string{"Bad"}}); fieldOf(err) != "labels" {
		t.Fatalf("bad label: %v", err)
	}
	ir := e.installRunner(t, "shared", "gpu", "big", "gpu")

	// The install runner is usable by both workspaces.
	createIn := CreateInput{Project: "app", Repo: "acme/app", Ref: "main"}
	t2, err := e.s.Create(e.ctx, other, e.carol, createIn)
	if err != nil {
		t.Fatal(err)
	}
	t1 := e.create(t, e.owner, e.alice, "")
	if _, err := e.s.Create(e.ctx, e.owner, e.alice, CreateInput{Project: "app", Repo: "acme/app", Ref: "main",
		Settings: plan.Partial{Labels: &[]string{"arm"}}}); fieldOf(err) != "settings.labels" {
		t.Fatalf("label nobody has: %v", err)
	}
	tl := e.createWith(t, e.owner, e.alice, plan.Partial{Labels: &[]string{"gpu"}})

	// Only owners and admins switch install runners off.
	if err := e.s.SetInstallRunners(e.ctx, e.member, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member switch: %v", err)
	}
	if err := e.s.SetInstallRunners(e.ctx, other, false); err != nil {
		t.Fatal(err)
	}
	if v, err := e.s.TaskLimits(e.ctx, other, e.carol); err != nil || v.InstallRunners {
		t.Fatalf("limits view: %+v %v", v, err)
	}
	if _, err := e.s.Create(e.ctx, other, e.carol, createIn); !errors.Is(err, ErrNoRunner) {
		t.Fatalf("switched off: %v", err)
	}

	// A runner without the label leaves the labelled task to the install runner.
	w, _ := e.runner(t, e.owner, "w")
	if got := ids(e.poll(t, w, 10).Tasks); len(got) != 1 || got[t1].ID == "" {
		t.Fatalf("workspace runner took %v", got)
	}
	leftovers := []runnerapi.Leftover{{Kind: "bucket", Name: "sl-x-dead"}}
	if got := ids(e.pollWith(t, ir, runnerapi.PollRequest{MaxTasks: 10, Leftovers: leftovers}).Tasks); len(got) != 1 || got[tl].ID == "" {
		t.Fatalf("install runner took %v", got)
	}
	if err := e.s.SetInstallRunners(e.ctx, other, true); err != nil {
		t.Fatal(err)
	}
	if got := ids(e.pollWith(t, ir, runnerapi.PollRequest{MaxTasks: 10, Leftovers: leftovers}).Tasks); len(got) != 2 || got[t2].ID == "" {
		t.Fatalf("install runner across workspaces took %v", got)
	}

	// Counts and leftovers name only the caller's workspace for non-admins.
	page, err := e.s.ListRunners(e.ctx, other, e.carol, pagination.Params{Limit: 50})
	if err != nil || len(page.Items) != 1 || page.InstallAdmin || !page.InstallRunners {
		t.Fatalf("other's runners: %+v %v", page, err)
	}
	if r := page.Items[0]; !r.Shared || r.CanEdit || r.OpenTasks != 1 || r.MemoryInUseMiB != testInstance.MemoryMiB ||
		len(r.Leftovers) != 0 || !slices.Equal(r.Labels, []string{"big", "gpu"}) || !r.Accepting {
		t.Fatalf("install runner as carol: %+v", r)
	}
	page, err = e.s.ListRunners(e.ctx, e.owner, e.alice, pagination.Params{Limit: 50})
	if err != nil || len(page.Items) != 2 || !page.InstallAdmin {
		t.Fatalf("team's runners: %+v %v", page, err)
	}
	for _, r := range page.Items {
		if r.ID == ir.ID && (r.OpenTasks != 2 || len(r.Leftovers) != 1 || !r.CanEdit) {
			t.Fatalf("install runner as admin: %+v", r)
		}
	}

	// Draining: rights, then no new claims.
	if _, err := e.s.UpdateRunner(e.ctx, e.owner, e.bob, ir.ID, RunnerPatch{Accepting: ptr(false)}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-admin drains: %v", err)
	}
	if _, err := e.s.UpdateRunner(e.ctx, e.owner, e.alice, ir.ID, RunnerPatch{Labels: &[]string{"x_"}}); fieldOf(err) != "labels" {
		t.Fatalf("bad label patch: %v", err)
	}
	r, err := e.s.UpdateRunner(e.ctx, e.owner, e.alice, ir.ID, RunnerPatch{Accepting: ptr(false), Labels: &[]string{"gpu", "gpu"}})
	if err != nil || r.Accepting || !slices.Equal(r.Labels, []string{"gpu"}) || r.Name != "shared" {
		t.Fatalf("drain: %+v %v", r, err)
	}
	e.create(t, e.owner, e.alice, "")
	if got := e.pollWith(t, ir, runnerapi.PollRequest{MaxTasks: 10}).Tasks; len(got) != 2 {
		t.Fatalf("draining runner claimed: %d tasks", len(got))
	}
	if err := e.s.DeleteRunner(e.ctx, other, e.carol, ir.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-admin delete: %v", err)
	}
	if err := e.s.DeleteRunner(e.ctx, other, e.alice, ir.ID); !errors.Is(err, ErrOpenTasks) {
		t.Fatalf("delete with tasks of another workspace: %v", err)
	}
}

// TestInstallAdminByGitHubID: install-admin rights follow the GitHub
// account id, so a second account that took a configured login (rename,
// typo) gets nothing.
func TestInstallAdminByGitHubID(t *testing.T) {
	e := setup(t)
	e.s.opts.InstallAdmins = []int64{1} // alice's GitHub id
	var imposter string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO users (github_id, login, github_token_enc) VALUES (99, 'alice', '') RETURNING id`).Scan(&imposter); err != nil {
		t.Fatal(err)
	}
	for who, want := range map[string]bool{e.alice: true, imposter: false, e.bob: false} {
		if got, err := e.s.isInstallAdmin(e.ctx, who); err != nil || got != want {
			t.Errorf("user %s: admin %v, %v; want %v", who, got, err, want)
		}
	}
	if _, _, err := e.s.CreateRunner(e.ctx, e.owner, imposter, RunnerInput{Name: "x", Shared: true}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("imposter made an install runner: %v", err)
	}
}

func TestConcurrentWorkspaceAndInstallClaims(t *testing.T) {
	e := setup(t)
	ir := e.installRunner(t, "shared")
	w, _ := e.runner(t, e.owner, "w")
	e.setLimits(t, "", Limits{MaxRunning: ptr(3)})
	for range 6 {
		e.create(t, e.owner, e.alice, "")
	}
	var wg sync.WaitGroup
	results := make([]runnerapi.PollResponse, 2)
	for i, c := range []caller{w, ir} {
		wg.Go(func() { results[i] = e.pollWith(t, c, runnerapi.PollRequest{MaxTasks: 10}) })
	}
	wg.Wait()
	if n := len(results[0].Tasks) + len(results[1].Tasks); n != 3 {
		t.Fatalf("two concurrent claims took %d tasks, limit 3", n)
	}
}

// TestInstallRunnerRoutes runs the runner routes of two workspaces' tasks
// on one install runner, and shows it cannot touch a task it was not given.
func TestInstallRunnerRoutes(t *testing.T) {
	e := setup(t)
	ir := e.installRunner(t, "shared")
	w, _ := e.runner(t, e.owner, "w")
	t3 := e.create(t, e.owner, e.alice, "")
	e.poll(t, w, 1)
	k := e.key(t, e.owner, e.alice, "team", true, nil)
	t1 := e.createWithPrompt(t, e.owner, e.alice, "go", "")
	t2, err := e.s.Create(e.ctx, e.otherOwner(), e.carol, CreateInput{Project: "app", Repo: "acme/app", Ref: "main"})
	if err != nil {
		t.Fatal(err)
	}
	got := ids(e.poll(t, ir, 10).Tasks)
	if len(got) != 2 || got[t1].ID == "" || got[t2].ID == "" {
		t.Fatalf("install runner took %v", got)
	}
	msg := got[t1].Agent.Messages[0].ID
	res := runnerapi.ResourcesReport{Resources: []runnerapi.Resource{{Kind: "namespace", Name: "sl-x-1", State: "created", At: time.Now()}}}
	for _, id := range []string{t1, t2} {
		if err := e.s.Report(e.ctx, ir, id, runnerapi.StateReport{State: runnerapi.StatePreparing}); err != nil {
			t.Fatal(err)
		}
		body, err := e.s.Code(e.ctx, ir, id)
		if err != nil {
			t.Fatalf("code of %s: %v", id, err)
		}
		b, _ := io.ReadAll(body)
		_ = body.Close()
		if string(b) != archive {
			t.Fatalf("archive %q", b)
		}
		if err := e.s.ReportResources(e.ctx, ir, id, res); err != nil {
			t.Fatal(err)
		}
		if err := e.s.Grow(e.ctx, ir, id, runnerapi.GrowRequest{Path: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if resp, err := e.s.RunnerAgentKey(e.ctx, ir, t1, runnerapi.AgentKeyRequest{KeyID: k.ID}); err != nil || resp.Value != keyValue("team") {
		t.Fatalf("key: %v", err)
	}
	if err := e.s.ReportMessage(e.ctx, ir, t1, msg, runnerapi.MessageReport{Status: "running"}); err != nil {
		t.Fatal(err)
	}
	usage := runnerapi.UsageReport{Items: []runnerapi.UsageItem{{KeyID: k.ID, MessageID: msg, Model: "claude-sonnet-4-5", Requests: 1, InputTokens: 3}}}
	if err := e.s.ReportUsage(e.ctx, ir, t1, usage); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM agent_usage WHERE task_id = $1`, t1).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("usage rows %d %v", rows, err)
	}

	// t3 is the workspace runner's.
	sha := strings.Repeat("a", 64)
	checks := map[string]error{
		"report":    e.s.Report(e.ctx, ir, t3, runnerapi.StateReport{State: runnerapi.StatePreparing}),
		"resources": e.s.ReportResources(e.ctx, ir, t3, res),
		"grow":      e.s.Grow(e.ctx, ir, t3, runnerapi.GrowRequest{Path: "x"}),
		"usage":     e.s.ReportUsage(e.ctx, ir, t3, usage),
		"message":   e.s.ReportMessage(e.ctx, ir, t3, msg, runnerapi.MessageReport{Status: "running"}),
	}
	_, checks["code"] = e.s.Code(e.ctx, ir, t3)
	_, checks["secrets"] = e.s.RunnerSecrets(e.ctx, ir, t3, runnerapi.SecretsRequest{ConfigSHA256: sha, Names: []string{"API_KEY"}})
	_, checks["key"] = e.s.RunnerAgentKey(e.ctx, ir, t3, runnerapi.AgentKeyRequest{KeyID: k.ID})
	for name, err := range checks {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s on another runner's task: %v", name, err)
		}
	}
}
