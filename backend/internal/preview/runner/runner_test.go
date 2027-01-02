package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/proxy"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const (
	taskID = "0b6f2a43-6f7e-4a52-9b1c-0d2e3f405162"
	commit = "0123456789abcdef0123456789abcdef01234567"
	host   = "1-web-abcdefghij"
	inst   = "abcd1234"
)

var key = []byte("0123456789abcdef0123456789abcdef")

const goodYAML = `version: 1
image: node:22-alpine
services:
  web:
    run: npm run dev
    port: 3000
    public: true
    ready_timeout: 1s
    env:
      PUBLIC_URL: ${preview.url}
      ALLOWED_HOST: ${preview.host}
`

type entry struct {
	name, body string
	dir        bool
}

func archive(t *testing.T, es ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range es {
		h := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.dir {
			h.Typeflag, h.Size = tar.TypeDir, 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func repo(t *testing.T, yml string) []byte {
	return archive(t,
		entry{name: "owner-repo-0123456/", dir: true},
		entry{name: "owner-repo-0123456/README.md", body: "hi"},
		entry{name: "owner-repo-0123456/.shiplog/preview.yml", body: yml},
	)
}

// fakeAPI records reports and serves code (the same for every task).
type fakeAPI struct {
	mu      sync.Mutex
	reports []runnerapi.StateReport // of taskID
	byTask  map[string][]runnerapi.StateReport
	secrets map[string]string           // project secrets
	repoTok func(w http.ResponseWriter) // answers PathRepoTokens
	code    []byte
	polls   []runnerapi.PollRequest
	tasks   []runnerapi.Task
	codeErr bool          // the code endpoint answers 500
	gate    chan struct{} // when set, a code download waits for it
	agent                 // milestone 2 endpoints
	m3                    // milestone 3 endpoints
	m5                    // milestone 5 endpoints
	m6                    // milestone 6 endpoints

	secretCalls, codeGets int
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer slr_test" || r.Header.Get(runnerapi.VersionHeader) != runnerapi.Major {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case runnerapi.PathPoll:
		var req runnerapi.PollRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.polls = append(f.polls, req)
		f.mu.Unlock()
		time.Sleep(10 * time.Millisecond) // a held poll
		_ = json.NewEncoder(w).Encode(runnerapi.PollResponse{Instance: inst, Tasks: f.tasks})
	case strings.Replace(runnerapi.PathState, "{id}", r.PathValue("id"), 1):
		var rep runnerapi.StateReport
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		if r.PathValue("id") == taskID {
			f.reports = append(f.reports, rep)
		}
		if f.byTask == nil {
			f.byTask = map[string][]runnerapi.StateReport{}
		}
		f.byTask[r.PathValue("id")] = append(f.byTask[r.PathValue("id")], rep)
		lost := rep.Namespace != "" && f.lostNamespace > 0
		if lost {
			f.lostNamespace--
		}
		f.mu.Unlock()
		if lost {
			http.Error(w, "answer lost", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case strings.Replace(runnerapi.PathSecrets, "{id}", r.PathValue("id"), 1):
		var req runnerapi.SecretsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res := runnerapi.SecretsResponse{Values: map[string]string{}, Missing: []string{}}
		f.mu.Lock()
		f.secretCalls++
		for _, n := range req.Names {
			if v, ok := f.secrets[n]; ok {
				res.Values[n] = v
			} else {
				res.Missing = append(res.Missing, n)
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(res)
	case strings.Replace(runnerapi.PathRepoTokens, "{id}", r.PathValue("id"), 1):
		f.repoTok(w)
	case strings.Replace(runnerapi.PathCode, "{id}", r.PathValue("id"), 1):
		f.mu.Lock()
		gate, codeErr := f.gate, f.codeErr
		f.codeGets++
		code := f.code
		f.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		if codeErr {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(code)
	case strings.Replace(runnerapi.PathResources, "{id}", r.PathValue("id"), 1),
		strings.Replace(runnerapi.PathGrow, "{id}", r.PathValue("id"), 1):
		f.serveM3(w, r)
	case strings.Replace(runnerapi.PathAgentKey, "{id}", r.PathValue("id"), 1),
		strings.Replace(strings.Replace(runnerapi.PathMessage, "{id}", r.PathValue("id"), 1), "{message}", r.PathValue("message"), 1),
		strings.Replace(runnerapi.PathUsage, "{id}", r.PathValue("id"), 1):
		f.serveAgent(w, r)
	case strings.Replace(runnerapi.PathWork, "{id}", r.PathValue("id"), 1),
		pushPath(runnerapi.PathPush, r.PathValue("id"), pushIDOf(r)),
		pushPath(runnerapi.PathPushToken, r.PathValue("id"), pushIDOf(r)):
		f.serveM5(w, r)
	case runnerapi.PathCloneToken:
		f.serveM6(w, r)
	default:
		http.NotFound(w, r)
	}
}

// changes are the reports of taskID that change its state or detail (with
// an event); reports carrying only choices or disk use are left out.
func (f *fakeAPI) changes() []runnerapi.StateReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []runnerapi.StateReport{}
	for _, r := range f.reports {
		if len(r.Events) > 0 {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeAPI) states() []string {
	out := []string{}
	for _, r := range f.changes() {
		out = append(out, r.State)
	}
	return out
}

func (f *fakeAPI) last() runnerapi.StateReport {
	c := f.changes()
	return c[len(c)-1]
}

// fakeRuntime is an in-memory runtime.Runtime. Every Job in a namespace's
// last Spec exists, with the status set in jobs (zero: running).
type fakeRuntime struct {
	unpacking bool
	mu        sync.Mutex
	ensured   []runtime.Spec
	last      map[string]runtime.Spec // by namespace
	jobs      map[string]runtime.JobStatus
	ready     bool
	notReady  map[string]bool // services never ready, whatever ready says
	problems  []string
	exists    map[string]bool
	deletes   []string
	goneAt    int // Delete reports gone from this call on (1-based)
	found     []runtime.Found
	statuses  int
	isoErrs   []error           // CheckIsolation answers these in turn, then nil
	ensureErr error             // Ensure fails with it while set
	addrs     map[string]string // Address of these services, by name (real listeners)
	exec      func(ctx context.Context, ns, svc string, e runtime.Exec) (int, error)
	onEnsure  func(runtime.Spec) // called in Ensure, before it applies
}

func (f *fakeRuntime) Ensure(_ context.Context, s runtime.Spec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ensureErr != nil {
		return f.ensureErr
	}
	if (s.TaskID == "") == (s.Pool == "") {
		return errors.New("fake runtime: exactly one of TaskID and Pool")
	}
	if f.onEnsure != nil {
		f.onEnsure(s)
	}
	f.ensured = append(f.ensured, s)
	f.exists[s.Namespace] = true
	if f.last == nil {
		f.last = map[string]runtime.Spec{}
	}
	f.last[s.Namespace] = s
	// Like the real runtime: a pool namespace carries its project until a
	// task takes it, then the task's label.
	for i, x := range f.found {
		if x.Namespace == s.Namespace && x.Pool != "" && s.TaskID != "" {
			f.found[i] = runtime.Found{Namespace: s.Namespace, TaskID: s.TaskID}
		}
	}
	if s.Pool != "" && !slices.ContainsFunc(f.found, func(x runtime.Found) bool { return x.Namespace == s.Namespace }) {
		f.found = append(f.found, runtime.Found{Namespace: s.Namespace, Pool: s.Pool})
	}
	return nil
}

func (f *fakeRuntime) Status(_ context.Context, ns string) (runtime.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses++
	st := runtime.Status{Exists: f.exists[ns], Ready: map[string]bool{"web": f.ready}, Problems: f.problems, Unpacking: f.unpacking, Jobs: map[string]runtime.JobStatus{}}
	for _, s := range f.last[ns].Services {
		// Asleep scales every service but NoCode ones to zero.
		st.Ready[s.Name] = f.ready && !f.notReady[s.Name] && (!f.last[ns].Asleep || s.NoCode)
	}

	for _, j := range f.last[ns].Jobs {
		st.Jobs[j.Name] = f.jobs[j.Name]
	}
	return st, nil
}

func (f *fakeRuntime) Delete(_ context.Context, ns string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, ns)
	for i, x := range f.found {
		if x.Namespace == ns {
			f.found[i].Deleting = true
		}
	}
	return len(f.deletes) >= f.goneAt, nil

}

func (f *fakeRuntime) List(context.Context, string) ([]runtime.Found, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.found, nil
}

func (f *fakeRuntime) Address(ns, svc string, port int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.addrs[svc]; ok {
		return a
	}
	return svc + "." + ns + ".svc:" + strconv.Itoa(port)
}

// Exec runs the scripted exec of the agent tests (milestone 2).
func (f *fakeRuntime) Exec(ctx context.Context, ns, svc string, e runtime.Exec) (int, error) {
	f.mu.Lock()
	run := f.exec
	f.mu.Unlock()
	if run == nil {
		return -1, errors.New("fake runtime: no exec")
	}
	return run(ctx, ns, svc, e)
}

func (f *fakeRuntime) CheckIsolation(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.isoErrs) == 0 {
		return nil
	}
	err := f.isoErrs[0]
	f.isoErrs = f.isoErrs[1:]
	return err
}

func setup(t *testing.T, code []byte) (*Runner, *fakeAPI, *fakeRuntime) {
	t.Helper()
	api := &fakeAPI{code: code}
	mux := http.NewServeMux()
	mux.Handle("/api/runner/poll", api)
	mux.Handle("/api/runner/tasks/{id}/{what}", api)
	mux.Handle("/api/runner/tasks/{id}/messages/{message}", api)
	mux.Handle("/api/runner/tasks/{id}/pushes/{push}", api)
	mux.Handle("/api/runner/tasks/{id}/pushes/{push}/token", api)
	mux.Handle(runnerapi.PathCloneToken, api)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	rt := &fakeRuntime{exists: map[string]bool{}, goneAt: 1, jobs: map[string]runtime.JobStatus{}}
	r, err := New(Options{
		API:           NewClient(srv.URL, "slr_test"),
		NewRuntime:    func(string) (runtime.Runtime, error) { return rt, nil },
		Routes:        proxy.NewTable(),
		Version:       "test",
		PreviewURL:    "https://{host}.preview.example.com",
		MaxTasks:      5,
		TaskMemoryMiB: 4096,
		TaskCPUMilli:  4000,
		DataDir:       t.TempDir(),
		CodeCacheMiB:  (2*MaxCode + MaxPrepared) >> 20,
		DefaultImage:  "toolchain:test",
		CodeBase:      "http://shiplog-runner.shiplog-runner.svc:8081",
	})
	if err != nil {
		t.Fatal(err)
	}
	r.startRecheck, r.deleteRecheck, r.retryAfter, r.isolationRetry = 20*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond
	r.rt, r.instance, r.checked = rt, inst, true
	// Runs after the test's context ends (cleanups run last first), before
	// the data volume is removed: no pass writes into a removed directory.
	t.Cleanup(r.wg.Wait)
	return r, api, rt
}

func pollTask(state, desired string, gen int64, approved ...string) runnerapi.Task {
	if approved == nil {
		approved = []string{}
	}
	return runnerapi.Task{
		ID: taskID, Number: 1, Generation: gen, Desired: desired, State: state,
		Repo: "owner/repo", Commit: commit, PreviewHost: host,
		PreviewKey: base64.StdEncoding.EncodeToString(key), ApprovedConfigs: approved,
		Kind: runnerapi.KindTask,
		Settings: runnerapi.Settings{
			Type: runnerapi.TypeFull, Env: map[string]string{}, MemoryMiB: 4096, DiskMiB: 10240,
			Data: runnerapi.DataSettings{Postgres: runnerapi.DataAuto, Redis: runnerapi.DataAuto, MinIO: runnerapi.DataAuto},
		},
	}
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func feed(t *testing.T, r *Runner, ctx context.Context, tasks ...runnerapi.Task) {
	t.Helper()
	if tasks == nil {
		tasks = []runnerapi.Task{}
	}
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: tasks})
	idle(t, r)
}

// idle waits until no task is being reconciled or waits for a recheck.
func idle(t *testing.T, r *Runner) {
	t.Helper()
	eventually(t, "idle", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, ts := range r.states {
			if ts.timerSet {
				return false
			}
		}
		return len(r.running) == 0
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func equal(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

func TestNeedsApproval(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	ctx := testCtx(t)
	feed(t, r, ctx, pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1))
	if got := api.states(); !equal(got, []string{"preparing", "needs_approval"}) {
		t.Fatalf("states %v", got)
	}
	rep := api.last()
	if rep.Config == nil || rep.Config.SHA256 != hash(goodYAML) || rep.Config.Body != goodYAML {
		t.Fatalf("config %+v", rep.Config)
	}
	// Same generation again: nothing new.
	feed(t, r, ctx, pollTask(runnerapi.StateNeedsApproval, runnerapi.DesiredRunning, 1))
	if len(api.states()) != 2 || len(rt.ensured) != 0 {
		t.Fatalf("repeated work: %v, %d ensures", api.states(), len(rt.ensured))
	}
	if _, ok := r.opt.Routes.Lookup(host); ok {
		t.Fatal("route for an unapproved task")
	}
}

func TestApprovedToReady(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	ctx := testCtx(t)
	feed(t, r, ctx, pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1))
	// Approval bumps the generation; the task starts and becomes ready.
	rt.ready = true
	feed(t, r, ctx, pollTask(runnerapi.StateNeedsApproval, runnerapi.DesiredRunning, 2, hash(goodYAML)))
	if got := api.states(); !equal(got, []string{"preparing", "needs_approval", "starting", "ready"}) {
		t.Fatalf("states %v", got)
	}
	if len(rt.ensured) != 1 {
		t.Fatalf("%d ensures", len(rt.ensured))
	}
	s := rt.ensured[0]
	ns := runtime.Namespace(inst, taskID)
	if s.Namespace != ns || s.Instance != inst || s.TaskID != taskID ||
		s.CodeURL != "http://shiplog-runner.shiplog-runner.svc:8081/code/"+taskID+"/"+runnerapi.Derive(key, "code") ||
		len(s.Services) != 1 || s.Services[0].Image != "node:22-alpine" || s.Services[0].ReadySecs != 1 ||
		s.Services[0].Env["PUBLIC_URL"] != "https://"+host+".preview.example.com" ||
		s.Services[0].Env["ALLOWED_HOST"] != host+".preview.example.com" || s.Limits.MemoryMiB != 4096 {
		t.Fatalf("spec %+v", s)
	}
	route, ok := r.opt.Routes.Lookup(host)
	if !ok || route.Address != "web."+ns+".svc:3000" || !bytes.Equal(route.Key, key) {
		t.Fatalf("route %+v %v", route, ok)
	}
	// A later pass of a ready task does not ensure or report again.
	feed(t, r, ctx, pollTask(runnerapi.StateReady, runnerapi.DesiredRunning, 2, hash(goodYAML)))
	if len(rt.ensured) != 1 || len(api.states()) != 4 {
		t.Fatalf("repeated work: %d ensures, %v", len(rt.ensured), api.states())
	}
}

func TestNotReadyInTimeFails(t *testing.T) {
	r, api, _ := setup(t, repo(t, goodYAML))
	feed(t, r, testCtx(t), pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(goodYAML)))
	eventually(t, "failed", func() bool { s := api.states(); return len(s) > 0 && s[len(s)-1] == "failed" })
	if d := api.last().Detail; d != "web: not ready after 1s" {
		t.Fatalf("detail %q", d)
	}
	if _, ok := r.opt.Routes.Lookup(host); ok {
		t.Fatal("route kept for a failed task")
	}
}

// Unpacking gigabytes of packages does not use up ready_timeout.
func TestUnpackingHoldsReadyTimeout(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	rt.unpacking = true
	r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(goodYAML))}})
	eventually(t, "starting", func() bool { s := api.states(); return len(s) > 0 && s[len(s)-1] == "starting" })
	time.Sleep(1500 * time.Millisecond) // the service has 1s
	if s := api.last().State; s != "starting" {
		t.Fatalf("%s while unpacking", s)
	}
	rt.mu.Lock()
	rt.unpacking = false
	rt.mu.Unlock()
	eventually(t, "failed", func() bool { return api.last().State == "failed" })
}

func TestFailedConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		code   func(*testing.T) []byte
		detail string
	}{
		"bad yaml":  {func(t *testing.T) []byte { return repo(t, "version: 1\nimage: [\n") }, "preview.yml"},
		"no config": {func(t *testing.T) []byte { return archive(t, entry{name: "r/README.md", body: "x"}) }, "no .shiplog/preview.yml at " + commit},
		"truncated": {func(t *testing.T) []byte { b := repo(t, goodYAML); return b[:len(b)-10] }, "the code archive is broken"},
	} {
		t.Run(name, func(t *testing.T) {
			r, api, rt := setup(t, tc.code(t))
			feed(t, r, testCtx(t), pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1))
			if got := api.states(); !equal(got, []string{"preparing", "failed"}) {
				t.Fatalf("states %v", got)
			}
			if d := api.last().Detail; !strings.Contains(d, tc.detail) {
				t.Fatalf("detail %q", d)
			}
			if len(rt.ensured) != 0 {
				t.Fatal("ensured a failed task")
			}
			if _, err := os.Stat(r.cache.path(taskID)); name == "truncated" && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("broken archive cached: %v", err)
			}
		})
	}
}

func TestDeleteToClosed(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	rt.goneAt = 3
	if err := os.WriteFile(r.cache.path(taskID), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.opt.Routes.Put(host, proxy.Route{Address: "x:1", Key: key})
	r.states[taskID] = &taskState{state: runnerapi.StateReady, host: host}
	feed(t, r, testCtx(t), pollTask(runnerapi.StateReady, runnerapi.DesiredDeleted, 3))
	eventually(t, "closed", func() bool { s := api.states(); return len(s) > 0 && s[len(s)-1] == "closed" })
	if got := api.states(); !equal(got, []string{"deleting", "closed"}) {
		t.Fatalf("states %v", got)
	}
	rt.mu.Lock()
	n := len(rt.deletes)
	rt.mu.Unlock()
	if n != 3 {
		t.Fatalf("%d deletes", n)
	}
	if _, err := os.Stat(r.cache.path(taskID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("code kept: %v", err)
	}
	if _, ok := r.opt.Routes.Lookup(host); ok {
		t.Fatal("route kept")
	}
}

func TestMissingTaskNeverTouched(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	rt.ready = true
	ctx := testCtx(t)
	feed(t, r, ctx, pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(goodYAML)))
	reports, ensures, statuses := len(api.states()), len(rt.ensured), rt.statuses

	// The task leaves the poll answer: route gone, nothing else happens.
	feed(t, r, ctx)
	r.kickAll(ctx)
	idle(t, r)
	if _, ok := r.opt.Routes.Lookup(host); ok {
		t.Fatal("route kept for a task not in the poll")
	}
	if len(api.states()) != reports || len(rt.ensured) != ensures || rt.statuses != statuses || len(rt.deletes) != 0 {
		t.Fatal("touched a task missing from the poll")
	}

	// Repair shows its namespace and another unknown one, deleting neither.
	other := runtime.Namespace(inst, "11111111-2222-3333-4444-555555555555")
	rt.found = []runtime.Found{{Namespace: runtime.Namespace(inst, taskID), TaskID: taskID}, {Namespace: other, TaskID: "11111111-2222-3333-4444-555555555555"},
		// On their way out, not leaks: the isolation probe and a closed task.
		{Namespace: "sl-" + inst + "-probe", TaskID: runtime.ProbeTask, Deleting: true},
		{Namespace: runtime.Namespace(inst, "22222222-2222-3333-4444-555555555555"), TaskID: "22222222-2222-3333-4444-555555555555", Deleting: true}}
	r.repair(ctx)
	if len(rt.deletes) != 0 || len(r.leftovers) != 2 || r.leftovers[0].Kind != runnerapi.ResourceNamespace {
		t.Fatalf("deletes %v leftovers %v", rt.deletes, r.leftovers)
	}
	res := httptest.NewRecorder()
	r.HealthHandler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if !strings.Contains(res.Body.String(), other) {
		t.Fatalf("readyz %s", res.Body.String())
	}
}

func TestBadTaskIgnored(t *testing.T) {
	r, api, rt := setup(t, nil)
	bad := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1)
	bad.ID = "../../etc"
	feed(t, r, testCtx(t), bad)
	if len(api.states()) != 0 || len(rt.ensured) != 0 || len(r.latest) != 0 {
		t.Fatal("acted on an invalid task")
	}
}

func TestCodeServer(t *testing.T) {
	r, _, _ := setup(t, nil)
	r.latest[taskID] = task{Task: pollTask("ready", "running", 1), key: key}
	if err := os.WriteFile(r.cache.path(taskID), []byte("tarball"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := r.CodeHandler()
	good := "/code/" + taskID + "/" + runnerapi.Derive(key, "code")
	for path, want := range map[string]int{
		good: http.StatusOK,
		"/code/" + taskID + "/" + runnerapi.Derive(key, "other"):                      http.StatusNotFound,
		"/code/" + taskID + "/":                                                       http.StatusNotFound,
		"/code/11111111-2222-3333-4444-555555555555/" + runnerapi.Derive(key, "code"): http.StatusNotFound,
		good + "/x": http.StatusNotFound,
		"/other/" + taskID + "/" + runnerapi.Derive(key, "code"): http.StatusNotFound,
	} {
		res := httptest.NewRecorder()
		h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != want {
			t.Errorf("%s: %d, want %d", path, res.Code, want)
		}
		if want == http.StatusOK && res.Body.String() != "tarball" {
			t.Errorf("body %q", res.Body.String())
		}
	}
}

func TestReadConfig(t *testing.T) {
	big := strings.Repeat("a", MaxConfig+1)
	for name, tc := range map[string]struct {
		es   []entry
		want string
		err  error
	}{
		"stripped":       {[]entry{{name: "pax/", dir: true}, {name: "o-r-1/.shiplog/preview.yml", body: "v"}}, "v", nil},
		"dot prefix":     {[]entry{{name: "./o-r-1/.shiplog/preview.yml", body: "v"}}, "v", nil},
		"top level only": {[]entry{{name: ".shiplog/preview.yml", body: "v"}}, "", errNoConfig},
		"too deep":       {[]entry{{name: "o-r-1/sub/.shiplog/preview.yml", body: "v"}}, "", errNoConfig},
		"missing":        {[]entry{{name: "o-r-1/README.md", body: "v"}}, "", errNoConfig},
		"at the limit":   {[]entry{{name: "o-r-1/.shiplog/preview.yml", body: big[1:]}}, big[1:], nil},
		"too big":        {[]entry{{name: "o-r-1/.shiplog/preview.yml", body: big}}, "", errConfigTooBig},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := readConfig(bytes.NewReader(archive(t, tc.es...)))
			if !errors.Is(err, tc.err) || string(got) != tc.want {
				t.Fatalf("got %d bytes, %v", len(got), err)
			}
		})
	}
}

func TestFetchIsAtomic(t *testing.T) {
	c, err := newCache(t.TempDir(), 2*MaxCode)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	open := func(context.Context, string) (io.ReadCloser, error) {
		calls++
		return io.NopCloser(bytes.NewReader(repo(t, goodYAML))), nil
	}
	for range 2 {
		if _, err := c.fetch(testCtx(t), taskID, open); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("downloaded %d times", calls)
	}
	left, _ := filepath.Glob(filepath.Join(c.dir, "*.tmp"))
	if len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

// testCtx ends with the test; pending rechecks then stop.
func testCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return ctx
}

func TestRun(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	r.rt, r.instance, r.checked = nil, "", false
	rt.ready = true
	api.tasks = []runnerapi.Task{pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 4, hash(goodYAML))}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	eventually(t, "ready", func() bool { s := api.states(); return len(s) > 0 && s[len(s)-1] == "ready" })
	eventually(t, "a later poll", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		return len(api.polls) > 2
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	first, later := api.polls[0], api.polls[len(api.polls)-1]
	api.mu.Unlock()
	if first.MaxTasks != 0 || first.Since != 0 || later.MaxTasks != 5 || later.Since != 4 || later.PreviewURL != r.opt.PreviewURL {
		t.Fatalf("polls %+v then %+v", first, later)
	}
	res := httptest.NewRecorder()
	r.HealthHandler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("readyz %d %s", res.Code, res.Body.String())
	}
}

// An idle runner must send since >= 1 after its first poll: the API answers
// since 0 at once, so it would poll in a tight loop.
func TestIdleRunnerPollsWithSince(t *testing.T) {
	r, api, _ := setup(t, nil)
	r.rt, r.instance, r.checked = nil, "", false
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	eventually(t, "later polls", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		return len(api.polls) > 2
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	for i, p := range api.polls[1:] {
		if p.Since < 1 {
			t.Fatalf("poll %d sent since %d", i+1, p.Since)
		}
	}
}

// A failed isolation check is repeated; once it passes the runner takes tasks.
func TestIsolationRechecked(t *testing.T) {
	r, api, rt := setup(t, nil)
	r.rt, r.instance, r.checked = nil, "", false
	rt.isoErrs = []error{errors.New("probe timed out"), errors.New("probe timed out")}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	eventually(t, "a poll asking for tasks", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		return len(api.polls) > 0 && api.polls[len(api.polls)-1].MaxTasks == 5
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.polls[1].MaxTasks != 0 {
		t.Fatalf("took tasks before isolation passed: %+v", api.polls[1])
	}
}

// A delete that lands while the code downloads stops the pass: nothing is
// created and no progress is reported for the deleted task.
func TestDeleteDuringDownload(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	api.gate = make(chan struct{})
	ctx := testCtx(t)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(goodYAML))}})
	eventually(t, "preparing", func() bool { s := api.states(); return len(s) == 1 })
	// Not feed: its wait for idle would race the download's cancel, which
	// may not be armed yet; the gate opening ends the download either way.
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{pollTask(runnerapi.StatePreparing, runnerapi.DesiredDeleted, 2, hash(goodYAML))}})
	close(api.gate)
	idle(t, r)
	if got := api.states(); !equal(got, []string{"preparing", "deleting", "closed"}) {
		t.Fatalf("states %v", got)
	}
	if len(rt.ensured) != 0 {
		t.Fatalf("ensured a deleted task %d times", len(rt.ensured))
	}
}

// After a restart lost the cache, a running preview whose code cannot be
// downloaded keeps retrying instead of failing.
func TestRunningPreviewSurvivesDownloadErrors(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	api.codeErr = true
	rt.ready = true
	ctx := testCtx(t)
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{pollTask(runnerapi.StateReady, runnerapi.DesiredRunning, 3, hash(goodYAML))}})
	eventually(t, "a detail", func() bool { s := api.states(); return len(s) > 0 })
	if rep := api.last(); rep.State != "ready" || !strings.Contains(rep.Detail, "cannot download the code") {
		t.Fatalf("report %+v", rep)
	}
	api.mu.Lock()
	api.codeErr = false
	api.mu.Unlock()
	eventually(t, "route back", func() bool { _, ok := r.opt.Routes.Lookup(host); return ok })
	for _, s := range api.states() {
		if s == "failed" {
			t.Fatalf("a running preview failed: %v", api.states())
		}
	}
}

func TestCacheBudget(t *testing.T) {
	c, err := newCache(t.TempDir(), 2*MaxCode)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.reserve(MaxCode); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.reserve(MaxCode); !errors.Is(err, errCacheFull) {
		t.Fatalf("third download allowed: %v", err)
	}
	c.release(MaxCode)
	if err := os.WriteFile(c.path(taskID), []byte("archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.reserve(MaxCode); !errors.Is(err, errCacheFull) {
		t.Fatalf("download allowed past a stored archive: %v", err)
	}
}
