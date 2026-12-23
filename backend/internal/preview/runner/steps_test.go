package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/data"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const (
	taskB       = "1b6f2a43-6f7e-4a52-9b1c-0d2e3f405162"
	secretVal   = "kit-token-0123456789"
	otherCommit = "fedcba9876543210fedcba9876543210fedcba98"
)

// fakePG is an in-memory data.Postgres.
type fakePG struct {
	mu        sync.Mutex
	ready     map[string]bool // template → finished
	tasks     map[string]bool
	begun     []string
	dropped   []string
	deleted   []string
	listed    []data.Template
	listedIDs []string
}

func newFakePG() *fakePG { return &fakePG{ready: map[string]bool{}, tasks: map[string]bool{}} }

func (f *fakePG) Check(context.Context) (int, error) { return 16, nil }
func (f *fakePG) TemplateReady(_ context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ready[name], nil
}
func (f *fakePG) BeginTemplate(_ context.Context, name string, _ []string) (config.PostgresValues, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.begun = append(f.begun, name)
	f.ready[name] = false
	return config.PostgresValues{Host: "postgres.shiplog-data.svc", Port: 5432, User: name, Password: "tpl-password-1234", Database: name}, nil
}
func (f *fakePG) FinishTemplate(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready[name] = true
	return nil
}
func (f *fakePG) EnsureTask(_ context.Context, inst, id, tpl, pw string) (config.PostgresValues, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.tasks[id] && !f.ready[tpl] {
		return config.PostgresValues{}, errors.New("template not ready")
	}
	f.tasks[id] = true
	n := data.TaskDatabase(inst, id)
	return config.PostgresValues{Host: "postgres.shiplog-data.svc", Port: 5432, User: n, Password: pw, Database: n}, nil
}
func (f *fakePG) HasTask(_ context.Context, _, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tasks[id], nil
}
func (f *fakePG) DeleteTask(_ context.Context, _, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tasks, id)
	f.deleted = append(f.deleted, id)
	return nil
}
func (f *fakePG) List(context.Context, string) ([]string, []data.Template, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listedIDs, f.listed, nil
}
func (f *fakePG) DropTemplate(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.ready, name)
	f.dropped = append(f.dropped, name)
	return nil
}

// fakeMinIO is an in-memory data.MinIO.
type fakeMinIO struct {
	mu         sync.Mutex
	buckets    map[string]bool // bucket → seeded
	failEnsure int             // the next failEnsure EnsureTasks fail after making the bucket
	puts       []string
	deleted    []string
}

func (f *fakeMinIO) Check(context.Context) error { return nil }
func (f *fakeMinIO) EnsureTask(_ context.Context, inst, id, secret string) (config.MinIOValues, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := data.TaskBucket(inst, id)
	seeded := f.buckets[b]
	f.buckets[b] = seeded
	if f.failEnsure > 0 {
		f.failEnsure--
		return config.MinIOValues{}, false, errors.New("attach policy: minio restarting")
	}
	return config.MinIOValues{Endpoint: "minio.shiplog-data.svc:9000", Bucket: b, AccessKey: data.TaskAccessKey(inst, id), SecretKey: secret}, seeded, nil
}
func (f *fakeMinIO) Put(_ context.Context, bucket, object string, r io.Reader, size int64) error {
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return errors.New("short read")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts = append(f.puts, bucket+"/"+object)
	return nil
}
func (f *fakeMinIO) MarkSeeded(_ context.Context, bucket string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buckets[bucket] = true
	return nil
}
func (f *fakeMinIO) DeleteTask(_ context.Context, inst, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.buckets, data.TaskBucket(inst, id))
	f.deleted = append(f.deleted, id)
	return nil
}
func (f *fakeMinIO) List(context.Context, string) ([]string, []string, error) { return nil, nil, nil }

// dataRunner is a runner with fake data servers whose config is goodYAML
// changed by mod (the parse hook, so the test does not depend on the
// parser's 1b syntax).
func dataRunner(t *testing.T, mod func(*config.Config)) (*Runner, *fakeAPI, *fakeRuntime, *fakePG, *fakeMinIO) {
	t.Helper()
	code := archive(t,
		entry{name: "o-r-1/.shiplog/preview.yml", body: goodYAML},
		entry{name: "o-r-1/package.json", body: "{}"},
		entry{name: "o-r-1/seed/a.txt", body: "a"},
		entry{name: "o-r-1/seed/b/c.txt", body: "c"},
	)
	r, api, rt := setup(t, code)
	api.secrets = map[string]string{"KIT": secretVal}
	pg, mn := newFakePG(), &fakeMinIO{buckets: map[string]bool{}}
	r.opt.Postgres, r.opt.MinIO, r.pgMajor = pg, mn, 16
	r.parse = func(b []byte) (*config.Config, error) {
		c, err := config.Parse(b)
		if err != nil {
			return nil, err
		}
		mod(c)
		return c, nil
	}
	return r, api, rt, pg, mn
}

func withPrepare(c *config.Config) {
	c.Image = ""
	c.Prepare = &config.Prepare{Run: []string{"npm ci", "npm run build"}, Secrets: []string{"KIT"}}
}

func withPostgres(c *config.Config) {
	c.Data.Postgres = &config.Postgres{Version: 16, Migrate: "npm run migrate", SeedFiles: []string{"db/seed.sql"}}
}

// branchTask is a task of id on ref (base branch main) at commit c.
func branchTask(id, ref, c string, gen int64) runnerapi.Task {
	t := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, gen, hash(goodYAML))
	t.ID, t.Ref, t.BaseBranch, t.Commit, t.Project = id, ref, "main", c, "p1"
	t.PreviewHost = "h" + id[:8]
	return t
}

// job waits for a Job whose name starts with prefix in the task's last Spec.
func job(t *testing.T, rt *fakeRuntime, id, prefix string) runtime.Job {
	t.Helper()
	var j runtime.Job
	eventually(t, "a "+prefix+" Job", func() bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		for _, x := range rt.last[runtime.Namespace(inst, id)].Jobs {
			if strings.HasPrefix(x.Name, prefix) {
				j = x
				return true
			}
		}
		return false
	})
	return j
}

func jobGone(t *testing.T, rt *fakeRuntime, id, name string) {
	t.Helper()
	eventually(t, name+" dropped", func() bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return !slices.ContainsFunc(rt.last[runtime.Namespace(inst, id)].Jobs, func(j runtime.Job) bool { return j.Name == name })
	})
}

func setJob(rt *fakeRuntime, name string, s runtime.JobStatus) {
	rt.mu.Lock()
	rt.jobs[name] = s
	rt.mu.Unlock()
}

func prepared(t *testing.T, body string) []byte {
	return archive(t, entry{name: "code/", dir: true}, entry{name: "code/node_modules/x/index.js", body: body}, entry{name: "home/.cache/x", body: "c"})
}

// postUpload posts an archive as the task's prepare Job does.
func postUpload(t *testing.T, r *Runner, id string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	r.CodeHandler().ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/prepared/"+id+"/"+runnerapi.Derive(key, "prepare-upload"), bytes.NewReader(body)))
	return res
}

// finishPrepare plays the prepare Job: upload, then done.
func finishPrepare(t *testing.T, r *Runner, rt *fakeRuntime, id string) runtime.Job {
	t.Helper()
	j := job(t, rt, id, "prepare-")
	if res := postUpload(t, r, id, prepared(t, "ok")); res.Code != http.StatusNoContent {
		t.Fatalf("upload: %d %s", res.Code, res.Body.String())
	}
	setJob(rt, j.Name, runtime.JobStatus{Done: true})
	jobGone(t, rt, id, j.Name)
	return j
}

func lastState(api *fakeAPI, id string) runnerapi.StateReport {
	api.mu.Lock()
	defer api.mu.Unlock()
	rs := api.byTask[id]
	if len(rs) == 0 {
		return runnerapi.StateReport{}
	}
	return rs[len(rs)-1]
}

func waitState(t *testing.T, api *fakeAPI, id, state string) runnerapi.StateReport {
	t.Helper()
	eventually(t, id+" "+state, func() bool { return lastState(api, id).State == state })
	return lastState(api, id)
}

// A task on the base branch builds the shared archive and template with the
// prepare secrets; the result is assigned, served and keyed by the project.
func TestSharedPrepareAndTemplate(t *testing.T) {
	r, api, rt, pg, _ := dataRunner(t, func(c *config.Config) { withPrepare(c); withPostgres(c) })
	rt.ready = true
	ctx := testCtx(t)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})

	j := job(t, rt, taskID, "prepare-")
	if j.SecretEnv["KIT"] != secretVal || j.Image != "toolchain:test" || j.Run != "set -e\nnpm ci\nnpm run build" ||
		j.UploadURL != r.opt.CodeBase+"/prepared/"+taskID+"/"+runnerapi.Derive(key, "prepare-upload") ||
		j.MemoryMiB != 4096-256 || j.TimeoutSecs != 1800 {
		t.Fatalf("prepare job %+v", j)
	}
	if d := waitState(t, api, taskID, "starting").Detail; d != "Installing packages" {
		t.Fatalf("detail %q", d)
	}
	finishPrepare(t, r, rt, taskID)

	tj := job(t, rt, taskID, "pgtpl-")
	if tj.Env["PGDATABASE"] == "" || tj.SecretEnv["PGPASSWORD"] != "tpl-password-1234" ||
		tj.Run != "npm run migrate\npsql -v ON_ERROR_STOP=1 -1 -f 'db/seed.sql'" || tj.TimeoutSecs != 1200 {
		t.Fatalf("template job %+v", tj)
	}
	setJob(rt, tj.Name, runtime.JobStatus{Done: true})
	waitState(t, api, taskID, "ready")

	pg.mu.Lock()
	begun, dropped := slices.Clone(pg.begun), slices.Clone(pg.dropped)
	pg.mu.Unlock()
	if len(begun) != 1 || !strings.HasPrefix(begun[0], "sl_"+inst+"_t_") || len(dropped) != 0 {
		t.Fatalf("templates begun %v dropped %v (a shared one is kept)", begun, dropped)
	}
	rt.mu.Lock()
	final := rt.last[runtime.Namespace(inst, taskID)]
	rt.mu.Unlock()
	if len(final.Jobs) != 0 || final.PreparedURL != r.opt.CodeBase+"/prepared/"+taskID+"/"+runnerapi.Derive(key, "prepared") {
		t.Fatalf("final spec %+v", final)
	}
	if !strings.HasPrefix(final.Services[0].Image, "toolchain:test") {
		t.Fatalf("default image not used: %+v", final.Services[0])
	}
	res := httptest.NewRecorder()
	r.CodeHandler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/prepared/"+taskID+"/"+runnerapi.Derive(key, "prepared"), nil))
	if res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), prepared(t, "ok")) {
		t.Fatalf("serve prepared: %d", res.Code)
	}
	// The upload secret does not read the archive.
	res = httptest.NewRecorder()
	r.CodeHandler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/prepared/"+taskID+"/"+runnerapi.Derive(key, "prepare-upload"), nil))
	if res.Code != http.StatusNotFound {
		t.Fatalf("read with the upload secret: %d", res.Code)
	}
	// The Job is gone, so is its upload.
	if res := postUpload(t, r, taskID, prepared(t, "again")); res.Code != http.StatusNotFound {
		t.Fatalf("upload after the Job: %d", res.Code)
	}
}

// Poisoned cache: a task on a feature branch gets no prepare secrets, and a
// second task on that branch builds its own archive and template instead
// of reusing the first's.
func TestPoisonedCache(t *testing.T) {
	r, api, rt, pg, _ := dataRunner(t, func(c *config.Config) { withPrepare(c); withPostgres(c) })
	rt.ready = true
	ctx := testCtx(t)
	a := branchTask(taskID, "feature", commit, 2)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{a}})
	ja := job(t, rt, taskID, "prepare-")
	if len(ja.SecretEnv) != 0 {
		t.Fatalf("feature branch got prepare secrets: %v", ja.SecretEnv)
	}
	eventually(t, "the event", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		for _, rep := range api.byTask[taskID] {
			for _, e := range rep.Events {
				if e.Message == "Installing packages; prepare.secrets are given only to previews of main" {
					return true
				}
			}
		}
		return false
	})
	finishPrepare(t, r, rt, taskID)
	setJob(rt, job(t, rt, taskID, "pgtpl-").Name, runtime.JobStatus{Done: true})
	waitState(t, api, taskID, "ready")

	b := branchTask(taskB, "feature", commit, 3)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{a, b}})
	jb := job(t, rt, taskB, "prepare-")
	if jb.Name == ja.Name || len(jb.SecretEnv) != 0 {
		t.Fatalf("second task reused %s or got secrets %v", ja.Name, jb.SecretEnv)
	}
	finishPrepare(t, r, rt, taskB)
	setJob(rt, job(t, rt, taskB, "pgtpl-").Name, runtime.JobStatus{Done: true})
	waitState(t, api, taskB, "ready")
	pg.mu.Lock()
	defer pg.mu.Unlock()
	if len(pg.begun) != 2 || pg.begun[0] == pg.begun[1] {
		t.Fatalf("templates %v: each task must build its own", pg.begun)
	}
	// A task's own template holds only its copy and is dropped at once.
	if !equal(pg.dropped, pg.begun) {
		t.Fatalf("own templates not dropped: %v", pg.dropped)
	}
	// Each archive lives in its task's own folder, removed with the task.
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range []string{taskID, taskB} {
		if p := r.prepared[id]; filepath.Dir(p) != filepath.Join(r.cache.prepared, id) {
			t.Fatalf("archive of %s at %s", id, p)
		}
	}
}

// A prepare without watch is keyed by the commit: another commit rebuilds,
// the same commit reuses.
func TestPrepareRebuiltForNewCommit(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, withPrepare)
	rt.ready = true
	ctx := testCtx(t)
	a := branchTask(taskID, "main", commit, 2)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{a}})
	ja := finishPrepare(t, r, rt, taskID)
	waitState(t, api, taskID, "ready")

	same := branchTask("2b6f2a43-6f7e-4a52-9b1c-0d2e3f405162", "main", commit, 3)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{a, same}})
	waitState(t, api, same.ID, "ready")
	rt.mu.Lock()
	for _, s := range rt.ensured {
		if s.TaskID == same.ID && len(s.Jobs) > 0 {
			rt.mu.Unlock()
			t.Fatalf("same commit built again: %+v", s.Jobs)
		}
	}
	rt.mu.Unlock()

	next := branchTask(taskB, "main", otherCommit, 4)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{a, same, next}})
	if jb := job(t, rt, taskB, "prepare-"); jb.Name == ja.Name {
		t.Fatalf("new commit reused %s", ja.Name)
	}
}

// A failed prepare or template Job is dropped (with its Secret) before the
// task fails, its message redacted; the next generation creates a new Job.
func TestFailedJobDroppedAndRecreated(t *testing.T) {
	for _, prefix := range []string{"prepare-", "pgtpl-"} {
		t.Run(prefix, func(t *testing.T) {
			r, api, rt, pg, _ := dataRunner(t, func(c *config.Config) { withPrepare(c); withPostgres(c) })
			ctx := testCtx(t)
			r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
			if prefix == "pgtpl-" {
				finishPrepare(t, r, rt, taskID)
			}
			j := job(t, rt, taskID, prefix)
			setJob(rt, j.Name, runtime.JobStatus{Failed: true, Message: "npm ERR! token " + secretVal + " and tpl-password-1234 rejected"})
			rep := waitState(t, api, taskID, "failed")
			if strings.Contains(rep.Detail, secretVal) || !strings.Contains(rep.Detail, "[secret KIT]") ||
				prefix == "pgtpl-" && !strings.Contains(rep.Detail, "and [secret postgres.password] rejected") {
				t.Fatalf("detail not redacted: %q", rep.Detail)
			}
			jobGone(t, rt, taskID, j.Name)
			if prefix == "pgtpl-" {
				pg.mu.Lock()
				dropped := slices.Clone(pg.dropped)
				pg.mu.Unlock()
				if len(dropped) != 1 {
					t.Fatalf("failed template not dropped: %v", dropped)
				}
			}
			r.mu.Lock()
			locks := len(r.locks)
			r.mu.Unlock()
			if locks != 0 {
				t.Fatalf("locks kept: %v", r.locks)
			}

			// A secret change bumps the generation: a new Job, not the failed one.
			setJob(rt, j.Name, runtime.JobStatus{})
			r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 3)}})
			if got := job(t, rt, taskID, prefix); got.Name != j.Name {
				t.Fatalf("job %s, want a new %s", got.Name, j.Name)
			}
			waitState(t, api, taskID, "starting")
		})
	}
}

// Repair never drops a template whose build this runner runs, drops stale
// ones otherwise, and only shows data of tasks the API did not list.
func TestRepairData(t *testing.T) {
	r, _, rt, pg, _ := dataRunner(t, withPostgres)
	ctx := testCtx(t)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
	job(t, rt, taskID, "pgtpl-")
	pg.mu.Lock()
	building := pg.begun[0]
	pg.listed = []data.Template{
		{Name: building}, // no comment yet: stale by age, but being built
		{Name: "sl_" + inst + "_t_00000000000000000000", Ready: true, LastUsed: time.Now().Add(-8 * 24 * time.Hour)},
		{Name: "sl_" + inst + "_t_11111111111111111111", Ready: true, LastUsed: time.Now()},
	}
	pg.listedIDs = []string{taskID, "99999999-2222-3333-4444-555555555555"}
	pg.mu.Unlock()
	r.repair(ctx)
	pg.mu.Lock()
	dropped, deleted := slices.Clone(pg.dropped), slices.Clone(pg.deleted)
	pg.mu.Unlock()
	if !equal(dropped, []string{"sl_" + inst + "_t_00000000000000000000"}) || len(deleted) != 0 {
		t.Fatalf("dropped %v deleted %v", dropped, deleted)
	}
	res := httptest.NewRecorder()
	r.HealthHandler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	b := res.Body.String()
	unknown := "database sl_" + inst + "_99999999222233334444555555555555"
	if !strings.Contains(b, `"unknown_data":["`+unknown+`"]`) {
		t.Fatalf("readyz %s", b)
	}
}

// An upload whose gzip-compressed tar holds a prepare secret (invisible in
// the compressed bytes) is refused, nothing is kept, and the task fails
// with the message naming the secret.
func TestUploadWithSecretRefused(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, withPrepare)
	ctx := testCtx(t)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
	j := job(t, rt, taskID, "prepare-")
	body := prepared(t, "//registry/:_authToken="+secretVal+"\n")
	if bytes.Contains(body, []byte(secretVal)) {
		t.Fatal("test archive is not compressed")
	}
	if res := postUpload(t, r, taskID, body); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("upload: %d", res.Code)
	}
	r.mu.Lock()
	path := r.uploads[taskID].path
	r.mu.Unlock()
	for _, p := range []string{path, path + ".part"} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s kept: %v", p, err)
		}
	}
	setJob(rt, j.Name, runtime.JobStatus{Failed: true, Message: "curl: (22) 422"})
	rep := waitState(t, api, taskID, "failed")
	if want := "prepare failed: prepare left the secret KIT in its result; read it from the environment instead of writing it to a file"; rep.Detail != want {
		t.Fatalf("detail %q", rep.Detail)
	}
}

func TestCheckPrepared(t *testing.T) {
	secrets := map[string]string{"A": "needle-value", "B": "x"}
	for name, tc := range map[string]struct {
		es   []entry
		want string // "" = accepted
	}{
		"clean":        {[]entry{{name: "code/", dir: true}, {name: "code/a", body: "hello"}, {name: "./home/.npm/b", body: ""}}, ""},
		"in content":   {[]entry{{name: "code/a", body: strings.Repeat("z", 70000) + "needle-value"}}, "secret A"},
		"in name":      {[]entry{{name: "home/needle-value.txt", body: ""}}, "secret A"},
		"short secret": {[]entry{{name: "code/a", body: "xyz"}}, "secret B"},
		"outside":      {[]entry{{name: "etc/passwd", body: ""}}, "outside code/ and home/"},
		"absolute":     {[]entry{{name: "/code/a", body: ""}}, "absolute"},
		"dotdot":       {[]entry{{name: "code/../../a", body: ""}}, ".."},
	} {
		t.Run(name, func(t *testing.T) {
			s := secrets
			if name != "short secret" {
				s = map[string]string{"A": "needle-value"}
			}
			// One byte per read: a value split across reads is still found.
			err := checkPrepared(iotest.OneByteReader(bytes.NewReader(archive(t, tc.es...))), s)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	// Not gzip, or cut short.
	if err := checkPrepared(strings.NewReader("plain"), nil); err == nil {
		t.Fatal("plain text accepted")
	}
	b := archive(t, entry{name: "code/a", body: "a"})
	if err := checkPrepared(bytes.NewReader(b[:len(b)-6]), nil); err == nil {
		t.Fatal("truncated archive accepted")
	}
}

func TestMatcherAcrossWrites(t *testing.T) {
	m := newMatcher(map[string]string{"S": "abcdef"})
	for _, p := range []string{"xxab", "c", "de", "f"} {
		if _, err := m.Write([]byte(p)); err != nil {
			var f secretFoundError
			if errors.As(err, &f) && p == "f" {
				return
			}
			t.Fatalf("write %q: %v", p, err)
		}
	}
	t.Fatal("split value not found")
}

func TestSecretsAndServers(t *testing.T) {
	for name, tc := range map[string]struct {
		mod    func(*config.Config)
		setup  func(*Runner, *fakeAPI)
		detail string
	}{
		"missing secrets": {withPrepare, func(_ *Runner, a *fakeAPI) { a.secrets = map[string]string{} },
			"missing project secrets: KIT. Add them on the project's Secrets page."},
		"no postgres": {withPostgres, func(r *Runner, _ *fakeAPI) { r.opt.Postgres = nil },
			"this runner has no shared Postgres; set SHIPLOG_POSTGRES_ADMIN_URL"},
		"postgres version": {withPostgres, func(r *Runner, _ *fakeAPI) { r.pgMajor = 17 },
			"data.postgres.version is 16, but the runner's shared Postgres runs 17"},
		"no minio": {func(c *config.Config) { c.Data.MinIO = &config.MinIO{} }, func(r *Runner, _ *fakeAPI) { r.opt.MinIO = nil },
			"this runner has no shared MinIO; set SHIPLOG_MINIO_URL"},
		"seed copied": {func(c *config.Config) { c.Data.MinIO = &config.MinIO{Seed: "seed"} }, func(r *Runner, _ *fakeAPI) {},
			""},
		// The bucket exists after the failed pass; the retry still seeds it.
		"seed retried": {func(c *config.Config) { c.Data.MinIO = &config.MinIO{Seed: "seed"} }, func(r *Runner, _ *fakeAPI) {
			r.opt.MinIO.(*fakeMinIO).failEnsure = 1
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r, api, rt, _, mn := dataRunner(t, tc.mod)
			tc.setup(r, api)
			rt.ready = true
			r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
			if tc.detail == "" {
				// Within limits: the seed is copied into a new bucket once.
				waitState(t, api, taskID, "ready")
				mn.mu.Lock()
				defer mn.mu.Unlock()
				if b := data.TaskBucket(inst, taskID); !equal(mn.puts, []string{b + "/a.txt", b + "/b/c.txt"}) || !mn.buckets[b] {
					t.Fatalf("puts %v, seeded %v", mn.puts, mn.buckets[b])
				}
				return
			}
			if rep := waitState(t, api, taskID, "failed"); rep.Detail != tc.detail {
				t.Fatalf("detail %q", rep.Detail)
			}
		})
	}
}

// The steps fill the values of database, bucket, Redis and secrets, and
// the task's Redis runs without code.
func TestDataValues(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, func(c *config.Config) {
		withPostgres(c)
		withPrepare(c)
		c.Data.Redis = &config.Redis{Version: 7}
		c.Data.MinIO = &config.MinIO{}
	})
	rt.ready = true
	ctx := testCtx(t)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
	finishPrepare(t, r, rt, taskID)
	setJob(rt, job(t, rt, taskID, "pgtpl-").Name, runtime.JobStatus{Done: true})
	waitState(t, api, taskID, "ready")
	rt.mu.Lock()
	s := rt.last[runtime.Namespace(inst, taskID)]
	rt.mu.Unlock()
	if len(s.Services) != 2 || s.Services[1].Name != "redis" || !s.Services[1].NoCode || s.Services[1].Image != "redis:7-alpine" ||
		s.Services[1].Port != 6379 || s.Services[1].MemoryMiB != 128 {
		t.Fatalf("services %+v", s.Services)
	}
	r.mu.Lock()
	v := r.states[taskID].gen.values
	r.mu.Unlock()
	if v.Postgres == nil || v.Postgres.Password != runnerapi.Derive(key, "postgres") || v.Redis.URL() != "redis://redis:6379/0" ||
		v.MinIO == nil || v.MinIO.Bucket != data.TaskBucket(inst, taskID) || v.MinIO.SecretKey != runnerapi.Derive(key, "minio")[:40] ||
		v.Secrets["KIT"] != secretVal {
		t.Fatalf("values %+v", v)
	}
}

// Delete removes the task's data and its own prepared archives.
func TestDeleteRemovesData(t *testing.T) {
	r, api, _, pg, mn := dataRunner(t, withPostgres)
	own := r.cache.preparedPath(taskID, "k", false)
	if err := os.MkdirAll(own[:len(own)-len("/k.tar.gz")], 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	del := branchTask(taskID, "main", commit, 3)
	del.Desired, del.State = runnerapi.DesiredDeleted, runnerapi.StateReady
	feed(t, r, testCtx(t), del)
	waitState(t, api, taskID, "closed")
	if !equal(pg.deleted, []string{taskID}) || !equal(mn.deleted, []string{taskID}) {
		t.Fatalf("deleted pg %v minio %v", pg.deleted, mn.deleted)
	}
	if _, err := os.Stat(own); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("own archive kept: %v", err)
	}
}

// A fresh task's services wait for its prepared archive: started beside
// the prepare Job, their code init would find no archive and crash-loop.
func TestFreshTaskServicesWaitForPrepare(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, withPrepare)
	rt.ready = true
	r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
	job(t, rt, taskID, "prepare-")
	rt.mu.Lock()
	svcs := rt.last[runtime.Namespace(inst, taskID)].Services
	rt.mu.Unlock()
	if len(svcs) != 0 {
		t.Fatalf("services beside the first prepare: %+v", svcs)
	}
	finishPrepare(t, r, rt, taskID)
	waitState(t, api, taskID, "ready")
}

// Repair drops old shared archives, but never one a task still uses.
func TestRepairKeepsAssignedArchives(t *testing.T) {
	r, _, _, _, _ := dataRunner(t, withPrepare)
	used, idle := r.cache.preparedPath(taskID, "used", true), r.cache.preparedPath(taskID, "idle", true)
	old := time.Now().Add(-2 * preparedMaxIdle)
	for _, p := range []string{used, idle} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !r.assign(taskID, used) {
		t.Fatal("assign refused an existing archive")
	}
	for _, p := range []string{used, idle} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	r.repair(testCtx(t))
	if _, err := os.Stat(used); err != nil {
		t.Fatalf("assigned archive dropped: %v", err)
	}
	if _, err := os.Stat(idle); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("idle archive kept: %v", err)
	}
	if r.assign(taskID, idle) {
		t.Fatal("assign accepted a dropped archive")
	}
}
