package tasks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

const (
	mainSHA = "0123456789abcdef0123456789abcdef01234567"
	archive = "\x1f\x8b fake tarball bytes"
)

// fakeGitHub knows users alice, bob and carol; acme/app has branch main, a
// tarball at mainSHA, served through a redirect like GitHub's codeload, and
// at mainSHA the preview.yml *previewYML ("" = none).
func fakeGitHub(t *testing.T, previewYML *string) *httptest.Server {
	people := map[string]int{"alice": 1, "bob": 2, "carol": 3}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok-")
		switch {
		case r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": people[who], "login": who})
		case r.URL.Path == "/repos/acme/app/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{"object": map[string]any{"sha": mainSHA, "type": "commit"}})
		case r.URL.Path == "/repos/acme/app/tarball/"+mainSHA:
			if who == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/codeload/acme/app.tar.gz", http.StatusFound)
		case r.URL.Path == "/codeload/acme/app.tar.gz":
			_, _ = io.WriteString(w, archive)
		case r.URL.Path == "/repos/acme/app/contents/.shiplog/preview.yml" && r.URL.Query().Get("ref") == mainSHA && *previewYML != "":
			_, _ = io.WriteString(w, *previewYML)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type env struct {
	ctx               context.Context
	pool              *pgxpool.Pool
	s                 *Service
	alice, bob, carol string // user ids
	team, other       string // workspace ids: alice owns team (bob member); carol owns other
	owner, member     workspaces.Current
	previewYML        string // served by the fake GitHub at mainSHA; "" = none
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	pool := dbtest.New(t, migrations.FS)
	e := &env{ctx: ctx, pool: pool}
	gh := fakeGitHub(t, &e.previewYML)
	vault, err := secrets.New(strings.Repeat("k", 32), "")
	if err != nil {
		t.Fatal(err)
	}
	us := users.New(pool, vault, gh.URL)
	ws := workspaces.New(pool, us, nil)
	store := projects.NewStore(pool)
	e.s = New(pool, vault, ws, store, map[string]coding.Agent{"claude": fakeAgent{}, "codex": fakeAgent{name: "codex"}}, Options{Instance: testInstance, MaxQueued: 20})
	for _, u := range []*string{&e.alice, &e.bob, &e.carol} {
		login := map[*string]string{&e.alice: "alice", &e.bob: "bob", &e.carol: "carol"}[u]
		if *u, err = us.UpsertFromToken(ctx, "tok-"+login); err != nil {
			t.Fatal(err)
		}
	}
	if e.team, err = ws.Create(ctx, e.alice, "team"); err != nil {
		t.Fatal(err)
	}
	if e.other, err = ws.Create(ctx, e.carol, "other"); err != nil {
		t.Fatal(err)
	}
	dbtest.Exec(t, pool, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, e.team, e.bob)
	for _, w := range []string{e.team, e.other} {
		if err := store.Save(ctx, w, manifest.Project{Slug: "app", Name: "App", Repos: []string{"acme/app"}}, false); err != nil {
			t.Fatal(err)
		}
	}
	// alice and carol can read acme/app on GitHub; bob cannot (yet).
	dbtest.Exec(t, pool, `INSERT INTO repo_access (user_id, full_name, readable) VALUES ($1, 'acme/app', true), ($2, 'acme/app', true), ($3, 'acme/app', false)`,
		e.alice, e.carol, e.bob)
	e.owner = workspaces.Current{ID: e.team, Role: workspaces.RoleOwner}
	e.member = workspaces.Current{ID: e.team, Role: workspaces.RoleMember}
	return e
}

func (e *env) runner(t *testing.T, cur workspaces.Current, name string) (caller, string) {
	t.Helper()
	r, token, err := e.s.CreateRunner(e.ctx, cur, e.alice, RunnerInput{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.s.authenticate(e.ctx, token)
	if err != nil || c.ID != r.ID || c.Instance != r.Instance {
		t.Fatalf("authenticate: %+v %v", c, err)
	}
	return c, token
}

func (e *env) create(t *testing.T, cur workspaces.Current, user, key string) string {
	t.Helper()
	id, err := e.s.Create(e.ctx, cur, user, CreateInput{Project: "app", Repo: "acme/app", Ref: "main", IdempotencyKey: key})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) poll(t *testing.T, c caller, maxTasks int) runnerapi.PollResponse {
	t.Helper()
	resp, err := e.s.Poll(e.ctx, c, runnerapi.PollRequest{PreviewURL: "https://{host}.p.example.com", MaxTasks: maxTasks})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

var testInstance = plan.Instance{MemoryMiB: 1024, MaxMemoryMiB: 8192, DiskMiB: 10240, MaxDiskMiB: 20480, IdleMinutes: 30}

var hostRE = regexp.MustCompile(`^\d+-app-[a-z2-7]{10}$`)

func TestCreateNumbersAndIdempotency(t *testing.T) {
	e := setup(t)
	in := CreateInput{Project: "app", Repo: "acme/app", Ref: "main"}
	if _, err := e.s.Create(e.ctx, e.owner, e.alice, in); !errors.Is(err, ErrNoRunner) {
		t.Fatalf("no runner: %v", err)
	}
	e.runner(t, e.owner, "r1")

	for name, c := range map[string]struct {
		in   CreateInput
		want error
	}{
		"unknown ref":     {CreateInput{Project: "app", Repo: "acme/app", Ref: "nope"}, ErrNoRef},
		"foreign repo":    {CreateInput{Project: "app", Repo: "acme/other", Ref: "main"}, ErrRepoNotInProject},
		"unknown project": {CreateInput{Project: "zzz", Repo: "acme/app", Ref: "main"}, ErrNoProject},
	} {
		if _, err := e.s.Create(e.ctx, e.owner, e.alice, c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}

	first := e.create(t, e.owner, e.alice, "k1")
	again := e.create(t, e.owner, e.alice, "k1")
	second := e.create(t, e.owner, e.alice, "")
	if first != again {
		t.Fatalf("same Idempotency-Key made a second task")
	}
	d1, err := e.s.Get(e.ctx, e.owner, e.alice, first)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := e.s.Get(e.ctx, e.owner, e.alice, second)
	if err != nil {
		t.Fatal(err)
	}
	if d1.Number != 1 || d2.Number != 2 || d1.Commit != mainSHA || d1.Title != "main" || d1.State != "queued" {
		t.Fatalf("tasks: %+v / %+v", d1.Summary, d2.Summary)
	}
	if d1.Events == nil || d1.Config != nil || d1.Runner != nil || d1.PreviewURL != "" || !d1.CanDelete || d1.CanApprove {
		t.Fatalf("fresh detail: %+v", d1)
	}
	// The key is per user, and expires after a day.
	dbtest.Exec(t, e.pool, `UPDATE tasks SET created_at = now() - interval '25 hours' WHERE id = $1`, first)
	if late := e.create(t, e.owner, e.alice, "k1"); late == first {
		t.Fatal("expired Idempotency-Key still returned the old task")
	}
	// Numbers are per workspace.
	e.runner(t, workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}, "r2")
	o := e.create(t, workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}, e.carol, "k1")
	od, err := e.s.Get(e.ctx, workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}, e.carol, o)
	if err != nil || od.Number != 1 {
		t.Fatalf("other workspace numbering: %+v %v", od.Summary, err)
	}
	var host string
	if err := e.pool.QueryRow(e.ctx, `SELECT preview_host FROM tasks WHERE id = $1`, first).Scan(&host); err != nil || !hostRE.MatchString(host) {
		t.Fatalf("preview host %q %v", host, err)
	}
}

func TestVisibility(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	id := e.create(t, e.owner, e.alice, "")
	all := pagination.Params{Limit: 50}

	// bob is a member but cannot read acme/app on GitHub.
	if page, err := e.s.List(e.ctx, e.member, e.bob, ListFilter{}, all); err != nil || len(page.Items) != 0 {
		t.Fatalf("bob list: %+v %v", page, err)
	}
	if _, err := e.s.Get(e.ctx, e.member, e.bob, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob get: %v", err)
	}
	if _, err := e.s.Open(e.ctx, e.member, e.bob, id, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob open: %v", err)
	}
	// carol is not in the workspace at all; asking with her own workspace finds nothing.
	carol := workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}
	if _, err := e.s.Get(e.ctx, carol, e.carol, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("carol get: %v", err)
	}
	if err := e.s.Delete(e.ctx, carol, e.carol, id, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("carol delete: %v", err)
	}

	dbtest.Exec(t, e.pool, `UPDATE repo_access SET readable = true WHERE user_id = $1`, e.bob)
	page, err := e.s.List(e.ctx, e.member, e.bob, ListFilter{}, all)
	if err != nil || len(page.Items) != 1 || page.Items[0].Project == nil || page.Items[0].CreatedBy.Login != "alice" {
		t.Fatalf("bob list after access: %+v %v", page, err)
	}
	d, err := e.s.Get(e.ctx, e.member, e.bob, id)
	if err != nil || d.CanDelete || d.CanApprove {
		t.Fatalf("bob detail: %+v %v", d, err)
	}
	if err := e.s.Delete(e.ctx, e.member, e.bob, id, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member deletes another's task: %v", err)
	}

	// Without its project, a task stays visible to owners and its creator only.
	bobs := e.create(t, e.member, e.bob, "")
	dbtest.Exec(t, e.pool, `DELETE FROM projects WHERE workspace_id = $1`, e.team)
	if page, _ := e.s.List(e.ctx, e.member, e.bob, ListFilter{}, all); len(page.Items) != 1 || page.Items[0].ID != bobs || page.Items[0].Project != nil {
		t.Fatalf("orphaned tasks for bob: %+v", page.Items)
	}
	if page, _ := e.s.List(e.ctx, e.owner, e.alice, ListFilter{}, all); len(page.Items) != 2 {
		t.Fatalf("orphaned tasks for owner: %+v", page.Items)
	}
}

func TestListPaginates(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "r")
	for range 3 {
		e.create(t, e.owner, e.alice, "")
	}
	p := pagination.Params{Limit: 2}
	first, err := e.s.List(e.ctx, e.owner, e.alice, ListFilter{}, p)
	if err != nil || len(first.Items) != 2 || first.NextCursor == "" || first.Items[0].Number != 3 {
		t.Fatalf("first page: %+v %v", first, err)
	}
	next, err := pagination.ParseParams(url.Values{"limit": {"2"}, "cursor": {first.NextCursor}})
	if err != nil {
		t.Fatal(err)
	}
	last, err := e.s.List(e.ctx, e.owner, e.alice, ListFilter{}, next)
	if err != nil || len(last.Items) != 1 || last.NextCursor != "" || last.Items[0].Number != 1 {
		t.Fatalf("last page: %+v %v", last, err)
	}
}

func TestClaimRespectsCapacityAndSkipLocked(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	for range 3 {
		e.create(t, e.owner, e.alice, "")
	}
	if got := e.poll(t, a, 0); len(got.Tasks) != 0 || got.Instance != a.Instance {
		t.Fatalf("max_tasks 0 claimed: %+v", got)
	}
	got := e.poll(t, a, 2)
	if len(got.Tasks) != 2 || got.Tasks[0].Number != 1 || got.Tasks[1].Number != 2 {
		t.Fatalf("a claimed %+v", got.Tasks)
	}
	key, err := base64.StdEncoding.DecodeString(got.Tasks[0].PreviewKey)
	if err != nil || len(key) != 32 || got.Tasks[0].ApprovedConfigs == nil {
		t.Fatalf("task for runner: %+v", got.Tasks[0])
	}
	if got := e.poll(t, a, 2); len(got.Tasks) != 2 {
		t.Fatalf("a over capacity: %d tasks", len(got.Tasks))
	}
	if got := e.poll(t, b, 5); len(got.Tasks) != 1 || got.Tasks[0].Number != 3 {
		t.Fatalf("b claimed %+v", got.Tasks)
	}

	// Concurrent polls by two runners never claim the same task twice.
	for range 6 {
		e.create(t, e.owner, e.alice, "")
	}
	var wg sync.WaitGroup
	results := make([]runnerapi.PollResponse, 2)
	for i, c := range []caller{a, b} {
		wg.Go(func() { results[i] = e.poll(t, c, 100) })
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, r := range results {
		for _, task := range r.Tasks {
			if seen[task.ID] {
				t.Fatalf("task %d claimed by both runners", task.Number)
			}
			seen[task.ID] = true
		}
	}
	if len(seen) != 9 {
		t.Fatalf("claimed %d of 9 tasks", len(seen))
	}
}

func TestRunnerReports(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	b, _ := e.runner(t, e.owner, "b")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)

	if err := e.s.Report(e.ctx, b, id, runnerapi.StateReport{State: "preparing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner's report: %v", err)
	}
	if _, err := e.s.Code(e.ctx, b, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other runner's code: %v", err)
	}
	for name, rep := range map[string]runnerapi.StateReport{
		"queued":     {State: "queued"},
		"bad level":  {State: "preparing", Events: []runnerapi.Event{{Level: "debug", Message: "x"}}},
		"bad sha":    {State: "needs_approval", Config: &runnerapi.Config{SHA256: strings.Repeat("0", 64), Body: "version: 1"}},
		"too many":   {State: "preparing", Events: make([]runnerapi.Event, runnerapi.MaxEvents+1)},
		"big config": {State: "needs_approval", Config: config(strings.Repeat("x", maxConfigBody+1))},
	} {
		var bad errBadReport
		if err := e.s.Report(e.ctx, a, id, rep); !errors.As(err, &bad) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "closed"}); !errors.Is(err, ErrBadClose) {
		t.Fatalf("closed while running: %v", err)
	}

	cfg := config("version: 1\nimage: node:22\n")
	long := strings.Repeat("é", maxMessage+10)
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "needs_approval", Detail: "needs approval", Config: cfg,
		Events: []runnerapi.Event{{Level: "info", Message: "first"}, {Level: "warn", Message: long}}}); err != nil {
		t.Fatal(err)
	}
	d, err := e.s.Get(e.ctx, e.owner, e.alice, id)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != "needs_approval" || d.Config == nil || d.Config.Approved || !d.CanApprove || d.Runner == nil || !d.Runner.Online ||
		len(d.Events) != 2 || d.Events[0].Message != "first" || len(d.Events[1].Message) != maxMessage {
		t.Fatalf("after report: %+v", d)
	}

	// Approval: owners only, an unseen hash is 404, and it wakes the task.
	if err := e.s.Approve(e.ctx, e.member, e.bob, "app", cfg.SHA256); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member approve: %v", err)
	}
	if err := e.s.Approve(e.ctx, e.owner, e.alice, "app", strings.Repeat("a", 64)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown config: %v", err)
	}
	gen := generation(t, e, id)
	if err := e.s.Approve(e.ctx, e.owner, e.alice, "app", cfg.SHA256); err != nil {
		t.Fatal(err)
	}
	bumped := generation(t, e, id)
	if bumped <= gen {
		t.Fatal("approve did not bump generation")
	}
	if err := e.s.Approve(e.ctx, e.owner, e.alice, "app", cfg.SHA256); err != nil || generation(t, e, id) != bumped {
		t.Fatalf("second approve: %v", err)
	}
	if got := e.poll(t, a, 1); len(got.Tasks[0].ApprovedConfigs) != 1 || got.Tasks[0].ApprovedConfigs[0] != cfg.SHA256 {
		t.Fatalf("approved configs: %+v", got.Tasks[0])
	}

	// Ready: the open link carries a ticket for this host.
	if _, err := e.s.Open(e.ctx, e.owner, e.alice, id, time.Now()); !errors.Is(err, ErrNotReady) {
		t.Fatalf("open before ready: %v", err)
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "ready"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	link, err := e.s.Open(e.ctx, e.owner, e.alice, id, now)
	if err != nil {
		t.Fatal(err)
	}
	task := e.poll(t, a, 1).Tasks[0]
	key, _ := base64.StdEncoding.DecodeString(task.PreviewKey)
	u, err := url.Parse(link)
	if err != nil || u.Host != task.PreviewHost+".p.example.com" || u.Path != runnerapi.TicketPath ||
		runnerapi.CheckTicket(key, task.PreviewHost, u.Query().Get(runnerapi.TicketParam), now) != nil {
		t.Fatalf("open link %q: %v", link, err)
	}
	if d, _ := e.s.Get(e.ctx, e.owner, e.alice, id); d.PreviewURL != "https://"+task.PreviewHost+".p.example.com" {
		t.Fatalf("preview url %q", d.PreviewURL)
	}

	// Delete: the runner gets desired=deleted, then may close it; later reports are ignored.
	if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
		t.Fatal(err)
	}
	if got := e.poll(t, a, 1); len(got.Tasks) != 1 || got.Tasks[0].Desired != "deleted" || got.Tasks[0].State != "ready" {
		t.Fatalf("after delete: %+v", got.Tasks)
	}
	if _, err := e.s.Open(e.ctx, e.owner, e.alice, id, time.Now()); !errors.Is(err, ErrNotReady) {
		t.Fatalf("open of a deleted task: %v", err)
	}
	// A pass that began before the delete reports progress: ignored.
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "starting", Events: []runnerapi.Event{{Level: "info", Message: "late"}}}); err != nil {
		t.Fatal(err)
	}
	if got := e.poll(t, a, 1); got.Tasks[0].State != "ready" {
		t.Fatalf("stale report applied to a deleted task: %+v", got.Tasks[0])
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "closed"}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "ready"}); err != nil {
		t.Fatalf("report after close: %v", err)
	}
	var state string
	var closed bool
	if err := e.pool.QueryRow(e.ctx, `SELECT state, closed_at IS NOT NULL FROM tasks WHERE id = $1`, id).Scan(&state, &closed); err != nil || state != "closed" || !closed {
		t.Fatalf("state %q closed %v %v", state, closed, err)
	}
	if got := e.poll(t, a, 1); len(got.Tasks) != 0 {
		t.Fatalf("closed task still listed: %+v", got.Tasks)
	}
}

func config(body string) *runnerapi.Config {
	sum := sha256.Sum256([]byte(body))
	return &runnerapi.Config{SHA256: hex.EncodeToString(sum[:]), Body: body}
}

func generation(t *testing.T, e *env, id string) int64 {
	t.Helper()
	var g int64
	if err := e.pool.QueryRow(e.ctx, `SELECT generation FROM tasks WHERE id = $1`, id).Scan(&g); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestDeleteUnclaimedClosesAtOnce(t *testing.T) {
	e := setup(t)
	e.runner(t, e.owner, "a")
	id := e.create(t, e.owner, e.alice, "")
	if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
		t.Fatal(err)
	}
	d, err := e.s.Get(e.ctx, e.owner, e.alice, id)
	if err != nil || d.State != "closed" || d.Desired != "deleted" {
		t.Fatalf("after delete: %+v %v", d.Summary, err)
	}
	if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}

func TestPollWaitsForChange(t *testing.T) {
	e := setup(t)
	defer func(w, every time.Duration) { pollWait, pollEvery = w, every }(pollWait, pollEvery)
	pollWait, pollEvery = 2*time.Second, 20*time.Millisecond // wide: a loaded CI database is slow
	a, _ := e.runner(t, e.owner, "a")
	id := e.create(t, e.owner, e.alice, "")
	got := e.poll(t, a, 1)
	gen := got.Tasks[0].Generation

	req := runnerapi.PollRequest{PreviewURL: "http://{host}.localhost:8080", MaxTasks: 1}
	timed := func(since int64) (runnerapi.PollResponse, time.Duration) {
		req.Since = since
		start := time.Now()
		resp, err := e.s.Poll(e.ctx, a, req)
		if err != nil {
			t.Fatal(err)
		}
		return resp, time.Since(start)
	}
	if _, took := timed(gen - 1); took >= pollWait {
		t.Fatalf("newer generation waited %v", took)
	}
	if resp, took := timed(gen); took < pollWait || len(resp.Tasks) != 1 {
		t.Fatalf("no change returned after %v with %d tasks", took, len(resp.Tasks))
	}
	go func() {
		time.Sleep(80 * time.Millisecond)
		if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
			t.Error(err)
		}
	}()
	if resp, took := timed(gen); took >= pollWait || resp.Tasks[0].Desired != "deleted" {
		t.Fatalf("change not noticed: %v %+v", took, resp.Tasks)
	}
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	req.Since = gen + 1
	if _, err := e.s.Poll(ctx, a, req); err == nil {
		t.Fatal("poll with a cancelled request succeeded")
	}
}

// A change to a task whose generation is below the runner's since (another
// of its tasks moved further ahead) must still end a held poll.
func TestPollWakesForOlderTask(t *testing.T) {
	e := setup(t)
	defer func(w, every time.Duration) { pollWait, pollEvery = w, every }(pollWait, pollEvery)
	pollWait, pollEvery = 2*time.Second, 20*time.Millisecond
	a, _ := e.runner(t, e.owner, "a")
	older := e.create(t, e.owner, e.alice, "")
	newer := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 2)
	for range 3 {
		if _, err := e.pool.Exec(e.ctx, `UPDATE tasks SET generation = nextval('task_generation_seq') WHERE id = $1`, newer); err != nil {
			t.Fatal(err)
		}
	}
	since := generation(t, e, newer)
	go func() {
		time.Sleep(80 * time.Millisecond)
		if err := e.s.Delete(e.ctx, e.owner, e.alice, older, false); err != nil {
			t.Error(err)
		}
	}()
	start := time.Now()
	if _, err := e.s.Poll(e.ctx, a, runnerapi.PollRequest{PreviewURL: "http://{host}.localhost:8080", MaxTasks: 2, Since: since}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took >= pollWait {
		t.Fatalf("delete of the older task was not noticed: waited %v", took)
	}
}

// A runner with no tasks must not be answered at once (it would poll in a
// tight loop), except on its first poll; new work wakes its held poll.
func TestPollIdleRunnerWaitsUntilWork(t *testing.T) {
	e := setup(t)
	defer func(w, every time.Duration) { pollWait, pollEvery = w, every }(pollWait, pollEvery)
	pollWait, pollEvery = 2*time.Second, 20*time.Millisecond
	a, _ := e.runner(t, e.owner, "a")
	req := runnerapi.PollRequest{PreviewURL: "http://{host}.localhost:8080", MaxTasks: 1}
	timed := func(since int64) (runnerapi.PollResponse, time.Duration) {
		t.Helper()
		req.Since = since
		start := time.Now()
		resp, err := e.s.Poll(e.ctx, a, req)
		if err != nil {
			t.Fatal(err)
		}
		return resp, time.Since(start)
	}
	if _, took := timed(0); took >= pollWait {
		t.Fatalf("first poll waited %v", took)
	}
	if resp, took := timed(1); took < pollWait || len(resp.Tasks) != 0 {
		t.Fatalf("idle poll answered after %v with %+v", took, resp.Tasks)
	}
	go func() {
		time.Sleep(80 * time.Millisecond)
		e.create(t, e.owner, e.alice, "")
	}()
	if resp, took := timed(1); took >= pollWait || len(resp.Tasks) != 1 {
		t.Fatalf("new task not claimed by the held poll: %v %+v", took, resp.Tasks)
	}
	// A server shutdown answers held polls at once.
	go func() {
		time.Sleep(80 * time.Millisecond)
		e.s.StopPolls()
	}()
	if resp, took := timed(generation(t, e, e.poll(t, a, 1).Tasks[0].ID)); took >= pollWait || len(resp.Tasks) != 1 {
		t.Fatalf("held poll not answered at shutdown: %v %+v", took, resp.Tasks)
	}
}

func TestDeleteRunner(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)
	if err := e.s.DeleteRunner(e.ctx, e.member, e.bob, a.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member delete: %v", err)
	}
	if err := e.s.DeleteRunner(e.ctx, workspaces.Current{ID: e.other, Role: workspaces.RoleOwner}, e.carol, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace delete: %v", err)
	}
	if err := e.s.DeleteRunner(e.ctx, e.owner, e.alice, a.ID); !errors.Is(err, ErrOpenTasks) {
		t.Fatalf("delete with open task: %v", err)
	}
	page, err := e.s.ListRunners(e.ctx, e.owner, e.alice, pagination.Params{Limit: 50})
	if err != nil || len(page.Items) != 1 || page.Items[0].OpenTasks != 1 || !page.Items[0].Online || page.Items[0].MaxTasks != 1 {
		t.Fatalf("runners: %+v %v", page, err)
	}
	if err := e.s.Delete(e.ctx, e.owner, e.alice, id, false); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Report(e.ctx, a, id, runnerapi.StateReport{State: "closed"}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DeleteRunner(e.ctx, e.owner, e.alice, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.authenticate(e.ctx, "slr_whatever"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown token: %v", err)
	}
}

func TestRunnerHTTP(t *testing.T) {
	e := setup(t)
	a, tokenA := e.runner(t, e.owner, "a")
	_, tokenB := e.runner(t, e.owner, "b")
	id := e.create(t, e.owner, e.alice, "")
	e.poll(t, a, 1)
	r := chi.NewRouter()
	e.s.RunnerRoutes(r)
	srv := httptest.NewServer(r)
	defer srv.Close()

	call := func(method, path, token, protocol, body string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if protocol != "" {
			req.Header.Set(runnerapi.VersionHeader, protocol)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	poll := `{"runner_version":"t","preview_url":"https://{host}.p.example.com","max_tasks":1,"since":0}`
	state := strings.Replace(runnerapi.PathState, "{id}", id, 1)
	code := strings.Replace(runnerapi.PathCode, "{id}", id, 1)
	for name, c := range map[string]struct {
		method, path, token, protocol, body string
		status                              int
		contains                            string
	}{
		"no token":         {"POST", runnerapi.PathPoll, "", "1", poll, 401, "token"},
		"bad token":        {"POST", runnerapi.PathPoll, "slr_nope", "1", poll, 401, "token"},
		"old runner":       {"POST", runnerapi.PathPoll, tokenA, "", poll, 426, "update the runner"},
		"new runner":       {"POST", runnerapi.PathPoll, tokenA, "2", poll, 426, "update shiplog"},
		"no host":          {"POST", runnerapi.PathPoll, tokenA, "1", `{"preview_url":"https://p.example.com"}`, 400, "{host}"},
		"bad scheme":       {"POST", runnerapi.PathPoll, tokenA, "1", `{"preview_url":"ftp://{host}.x"}`, 400, "http"},
		"host in path":     {"POST", runnerapi.PathPoll, tokenA, "1", `{"preview_url":"https://p.example.com/{host}"}`, 400, "{host}."},
		"host not first":   {"POST", runnerapi.PathPoll, tokenA, "1", `{"preview_url":"https://app.{host}.example.com"}`, 400, "{host}."},
		"unknown field":    {"POST", runnerapi.PathPoll, tokenA, "1", `{"preview_url":"https://{host}.x","extra":1}`, 400, "extra"},
		"poll":             {"POST", runnerapi.PathPoll, tokenA, "1", poll, 200, `"preview_host"`},
		"other's state":    {"POST", state, tokenB, "1", `{"state":"preparing"}`, 404, ""},
		"bad state":        {"POST", state, tokenA, "1", `{"state":"bogus"}`, 400, "bogus"},
		"state":            {"POST", state, tokenA, "1", `{"state":"preparing","detail":"fetching"}`, 204, ""},
		"other's code":     {"GET", code, tokenB, "1", "", 404, ""},
		"code":             {"GET", code, tokenA, "1", "", 200, archive},
		"not a task id":    {"GET", strings.Replace(runnerapi.PathCode, "{id}", "x", 1), tokenA, "1", "", 404, ""},
		"closed premature": {"POST", state, tokenA, "1", `{"state":"closed"}`, 409, "desired"},
	} {
		status, body := call(c.method, c.path, c.token, c.protocol, c.body)
		if status != c.status || !strings.Contains(body, c.contains) {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	var resp runnerapi.PollResponse
	_, body := call("POST", runnerapi.PathPoll, tokenA, "1", poll)
	if err := json.Unmarshal([]byte(body), &resp); err != nil || resp.Instance != a.Instance || len(resp.Tasks) != 1 || resp.Tasks[0].Commit != mainSHA {
		t.Fatalf("poll body %s: %v", body, err)
	}
}

func TestValidRef(t *testing.T) {
	for ref, want := range map[string]bool{
		"main": true, "feature/x-1": true, mainSHA: true, "v1.2.3": true,
		"": false, "a..b": false, "-x": false, "a b": false, "a~1": false, "x.lock": false, "a/": false, "@{-1}": false, "a\x00": false,
	} {
		if ValidRef(ref) != want {
			t.Errorf("ValidRef(%q) = %v", ref, !want)
		}
	}
}
