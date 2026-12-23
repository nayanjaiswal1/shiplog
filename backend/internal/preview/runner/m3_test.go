package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/data"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// m3 is the fake API's milestone 3 part (under fakeAPI.mu).
type m3 struct {
	resStatus int // the resources endpoint answers it; 0 = 204
	resCalls  int
	resources map[string][]runnerapi.Resource // accepted, by task
	grows     []runnerapi.GrowRequest
}

func (f *fakeAPI) serveM3(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/grow") {
		var req runnerapi.GrowRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.grows = append(f.grows, req)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var rep runnerapi.ResourcesReport
	if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.resCalls++
	if f.resStatus != 0 {
		http.Error(w, "refused", f.resStatus)
		return
	}
	if f.resources == nil {
		f.resources = map[string][]runnerapi.Resource{}
	}
	f.resources[id] = append(f.resources[id], rep.Resources...)
	w.WriteHeader(http.StatusNoContent)
}

func TestLedgerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	l, err := openLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.set(taskID, runnerapi.ResourceNamespace, "sl-a-1", false, runnerapi.ResourceCreating); err != nil {
		t.Fatal(err)
	}
	if err := l.failed(taskID, runnerapi.ResourceNamespace, "sl-a-1", false, runnerapi.ResourceCreating, "quota exceeded"); err != nil {
		t.Fatal(err)
	}
	if err := l.set(taskID, runnerapi.ResourceDatabase, "sl_a_1", true, runnerapi.ResourceCreated); err != nil {
		t.Fatal(err)
	}
	// A rewrite replaces the file whole and leaves no temp file.
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	again, err := openLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	ns, ok := again.get(taskID, runnerapi.ResourceNamespace, "sl-a-1")
	if !ok || ns.State != runnerapi.ResourceCreating || ns.Attempts != 1 || ns.Error != "quota exceeded" || ns.Shared {
		t.Fatalf("namespace %+v", ns)
	}
	db, ok := again.get(taskID, runnerapi.ResourceDatabase, "sl_a_1")
	if !ok || db.State != runnerapi.ResourceCreated || !db.Shared || !db.At.After(ns.At) {
		t.Fatalf("database %+v", db)
	}
	// Oldest first.
	if rs := again.unreported()[taskID]; len(rs) != 2 || rs[0].Kind != runnerapi.ResourceNamespace {
		t.Fatalf("unreported %+v", rs)
	}
	// A broken file is an error, not an empty ledger.
	if err := os.WriteFile(filepath.Join(dir, ledgerFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openLedger(dir); err == nil {
		t.Fatal("opened a broken ledger")
	}
}

// restart is a new runner on the same data volume and fakes.
func restart(t *testing.T, r *Runner, rt *fakeRuntime) *Runner {
	t.Helper()
	r2, err := New(r.opt)
	if err != nil {
		t.Fatal(err)
	}
	r2.startRecheck, r2.deleteRecheck, r2.retryAfter, r2.isolationRetry = r.startRecheck, r.deleteRecheck, r.retryAfter, r.isolationRetry
	r2.rt, r2.instance, r2.checked = rt, inst, true
	t.Cleanup(r2.wg.Wait)
	return r2
}

// The namespace is recorded creating before it is made; failed attempts
// count; a restarted runner finishes the create, then the delete.
func TestRecordBeforeCreate(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	rt.ready = true
	rt.ensureErr = errors.New("apiserver unavailable")
	ns := runtime.Namespace(inst, taskID)
	ctx1, stop := context.WithCancel(context.Background())
	r.handle(ctx1, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 2, hash(goodYAML))}})
	eventually(t, "two failed creates", func() bool {
		e, _ := r.ledger.get(taskID, runnerapi.ResourceNamespace, ns)
		return e.Attempts >= 2
	})
	stop()
	idle(t, r)
	r.wg.Wait()
	// The ledger keeps each resource's current step; the API saw this one.
	reported := func(rr *Runner) runnerapi.Resource {
		t.Helper()
		if !rr.flush(context.Background()) {
			t.Fatal("flush left entries")
		}
		api.mu.Lock()
		defer api.mu.Unlock()
		rs := api.resources[taskID]
		return rs[len(rs)-1]
	}
	if x := reported(r); x.State != runnerapi.ResourceCreating || x.Attempts < 2 || x.Kind != runnerapi.ResourceNamespace || x.Name != ns {
		t.Fatalf("reported %+v", x)
	}

	// What the restarted runner reads from disk.
	r2 := restart(t, r, rt)
	e, ok := r2.ledger.get(taskID, runnerapi.ResourceNamespace, ns)
	if !ok || e.State != runnerapi.ResourceCreating || e.Error != "apiserver unavailable" {
		t.Fatalf("after restart %+v", e)
	}
	rt.mu.Lock()
	rt.ensureErr = nil
	rt.mu.Unlock()
	ctx := testCtx(t)
	r2.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{pollTask(runnerapi.StateStarting, runnerapi.DesiredRunning, 2, hash(goodYAML))}})
	waitState(t, api, taskID, "ready")
	if x := reported(r2); x.State != runnerapi.ResourceCreated || x.Attempts != 0 || x.Error != "" {
		t.Fatalf("after create %+v", x)
	}
	r2.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{pollTask(runnerapi.StateReady, runnerapi.DesiredDeleted, 3, hash(goodYAML))}})
	waitState(t, api, taskID, "closed")
	if x := reported(r2); x.State != runnerapi.ResourceDeleted {
		t.Fatalf("after delete %+v", x)
	}
	// Closed, reported and deleted: pruned.
	if _, ok := r2.ledger.get(taskID, runnerapi.ResourceNamespace, ns); ok {
		t.Fatal("entry of a closed task kept")
	}
}

func TestFlusher(t *testing.T) {
	r, api, _ := setup(t, nil)
	ctx := testCtx(t)
	tk := task{Task: pollTask(runnerapi.StateReady, runnerapi.DesiredRunning, 1), key: key}
	r.latest[taskID] = tk
	if err := r.record(tk, runnerapi.ResourceBucket, "sl-b", true, runnerapi.ResourceCreating); err != nil {
		t.Fatal(err)
	}
	// A passing error keeps the entry.
	api.mu.Lock()
	api.resStatus = http.StatusBadGateway
	api.mu.Unlock()
	if r.flush(ctx) {
		t.Fatal("flush clean after a 502")
	}
	if len(r.ledger.unreported()[taskID]) != 1 {
		t.Fatal("entry lost after a 502")
	}
	// Accepted: reported, kept until the task closes.
	api.mu.Lock()
	api.resStatus = 0
	api.mu.Unlock()
	if !r.flush(ctx) || len(r.ledger.unreported()) != 0 {
		t.Fatal("not reported")
	}
	if _, ok := r.ledger.get(taskID, runnerapi.ResourceBucket, "sl-b"); !ok {
		t.Fatal("reported entry of an open task pruned")
	}
	// A 404 (the API does not know the task) drops the entries.
	if err := r.record(tk, runnerapi.ResourceBucket, "sl-b", true, runnerapi.ResourceCreated); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	api.resStatus = http.StatusNotFound
	api.mu.Unlock()
	if !r.flush(ctx) {
		t.Fatal("a 404 is retried")
	}
	if _, ok := r.ledger.get(taskID, runnerapi.ResourceBucket, "sl-b"); ok {
		t.Fatal("entry kept after a 404")
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.resCalls != 3 {
		t.Fatalf("%d calls", api.resCalls)
	}
}

// backendRoute is a runner with a UI-only task (taskID) whose shared
// backend (taskB) serves api on a real listener.
func backendRoute(t *testing.T) (*Runner, *httptest.Server, string) {
	t.Helper()
	r, _, rt := setup(t, nil)
	be := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Upgrade") != "websocket" {
			_, _ = io.WriteString(w, req.URL.RequestURI())
			return
		}
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = brw.Flush()
		line, _ := brw.ReadString('\n')
		_, _ = conn.Write([]byte("echo " + line))
	}))
	t.Cleanup(be.Close)
	rt.addrs = map[string]string{"api": be.Listener.Addr().String()}
	ui := pollTask(runnerapi.StateReady, runnerapi.DesiredRunning, 1)
	ui.Settings.Type, ui.BackendID = runnerapi.TypeUI, taskB
	b := pollTask(runnerapi.StateReady, runnerapi.DesiredRunning, 1)
	b.ID, b.Kind = taskB, runnerapi.KindBackend
	r.latest[taskID], r.latest[taskB] = task{Task: ui, key: key}, task{Task: b, key: key}
	r.states[taskID] = &taskState{shown: runnerapi.StateReady}
	r.states[taskB] = &taskState{shown: runnerapi.StateReady, ports: map[string]int{"api": 8000}}
	srv := httptest.NewServer(r.CodeHandler())
	t.Cleanup(srv.Close)
	return r, srv, "/backend/" + taskID + "/" + runnerapi.Derive(key, "backend")
}

func TestBackendRoute(t *testing.T) {
	r, srv, base := backendRoute(t)
	get := func(path string) (int, string) {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := get(base + "/api/v1/items%2F7?q=a%20b&x=1"); code != http.StatusOK || body != "/v1/items%2F7?q=a%20b&x=1" {
		t.Fatalf("proxied: %d %q", code, body)
	}
	if code, body := get(base + "/api"); code != http.StatusOK || body != "/" {
		t.Fatalf("root: %d %q", code, body)
	}
	for name, path := range map[string]string{
		"wrong secret":    "/backend/" + taskID + "/" + runnerapi.Derive(key, "code") + "/api/x",
		"unknown service": base + "/web/x",
		"not a UI task":   "/backend/" + taskB + "/" + runnerapi.Derive(key, "backend") + "/api/x",
		"unknown task":    "/backend/11111111-2222-3333-4444-555555555555/" + runnerapi.Derive(key, "backend") + "/api/x",
		"no service":      base,
	} {
		if code, _ := get(path); code != http.StatusNotFound {
			t.Errorf("%s: %d", name, code)
		}
	}
	r.mu.Lock()
	r.states[taskB].shown = runnerapi.StateStarting
	r.mu.Unlock()
	if code, body := get(base + "/api/x"); code != http.StatusServiceUnavailable || !strings.Contains(body, "not ready") {
		t.Fatalf("backend starting: %d %q", code, body)
	}
	r.mu.Lock()
	r.states[taskB].shown, r.states[taskID].paused = runnerapi.StateReady, true
	r.mu.Unlock()
	if code, body := get(base + "/api/x"); code != http.StatusServiceUnavailable || !strings.Contains(body, "full stack") {
		t.Fatalf("paused: %d %q", code, body)
	}
}

func TestBackendRouteWebSocket(t *testing.T) {
	_, srv, base := backendRoute(t)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "GET %s/api/ws HTTP/1.1\r\nHost: runner\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", base)
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", res.StatusCode)
	}
	if _, err := io.WriteString(conn, "ping\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := br.ReadString('\n'); err != nil || line != "echo ping\n" {
		t.Fatalf("read %q %v", line, err)
	}
}

// uiConfig makes goodYAML a project with a UI service (web, in types.ui)
// and a backend service (api) that web reaches by its URL.
func uiConfig(c *config.Config) {
	c.Types.UI = []string{"web"}
	c.Services[0].Dir, c.Services[0].ReadyTimeout = "web", time.Minute
	c.Services[0].Env["API_URL"] = "${services.api.url}"
	c.Services = append([]config.Service{{Name: "api", Dir: "api", Run: "go run .", Port: 8000, MemoryMiB: 512,
		ReadyTimeout: time.Minute, Env: map[string]string{"PORT": "8000"}}}, c.Services...)
}

// A UI-only task waits in starting for its shared backend, then runs only
// its UI services, reaching the backend through the runner.
func TestUITaskWaitsForBackend(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, uiConfig)
	ctx := testCtx(t)
	ui := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 2, hash(goodYAML))
	ui.Settings.Type, ui.BackendID, ui.Settings.Env = runnerapi.TypeUI, taskB, map[string]string{"FEATURE": "on"}
	b := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 2, hash(goodYAML))
	b.ID, b.Kind, b.Number, b.PreviewHost = taskB, runnerapi.KindBackend, 2, "2-web-backendxx"
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{ui, b}})
	eventually(t, "the UI task waits", func() bool {
		rep := lastState(api, taskID)
		return rep.State == "starting" && rep.Detail == "Waiting for the shared backend (#2)"
	})
	rt.mu.Lock()
	rt.ready = true
	rt.mu.Unlock()
	waitState(t, api, taskB, "ready")
	waitState(t, api, taskID, "ready")

	rt.mu.Lock()
	be, us := rt.last[runtime.Namespace(inst, taskB)], rt.last[runtime.Namespace(inst, taskID)]
	rt.mu.Unlock()
	if len(be.Services) != 1 || be.Services[0].Name != "api" || be.Services[0].Env["FEATURE"] != "" {
		t.Fatalf("backend services %+v", be.Services)
	}
	if _, ok := r.opt.Routes.Lookup(b.PreviewHost); ok {
		t.Fatal("a shared backend got a public route")
	}
	want := r.opt.CodeBase + "/backend/" + taskID + "/" + runnerapi.Derive(key, "backend") + "/api"
	if len(us.Services) != 1 || us.Services[0].Name != "web" || us.Services[0].Env["API_URL"] != want || us.Services[0].Env["FEATURE"] != "on" {
		t.Fatalf("UI services %+v", us.Services)
	}
	if _, ok := r.opt.Routes.Lookup(host); !ok {
		t.Fatal("no route for the UI task")
	}
}

// A file_changed outside types.ui and inside /code pauses the backend
// route and asks the API once to make the task full stack.
func TestGrowDetection(t *testing.T) {
	r, api, _ := setup(t, nil)
	ui := pollTask(runnerapi.StateReady, runnerapi.DesiredRunning, 1)
	ui.Settings.Type, ui.BackendID = runnerapi.TypeUI, taskB
	r.latest[taskID] = task{Task: ui, key: key}
	ts := &taskState{cfg: &config.Config{Types: config.Types{UI: []string{"web"}}}}
	r.states[taskID] = ts
	ctx := testCtx(t)
	for _, p := range []string{"web/src/app.tsx", "/code/web/x.css", "/tmp/scratch.go", "/codex/api/main.go", "../api/main.go", "/home/agent/.claude/x"} {
		r.fileChanged(ctx, taskID, p)
	}
	r.mu.Lock()
	paused := ts.paused
	r.mu.Unlock()
	if paused {
		t.Fatal("paused by a change inside types.ui or outside /code")
	}
	r.fileChanged(ctx, taskID, "/code/api/main.go")
	r.fileChanged(ctx, taskID, "api/other.go")
	r.wg.Wait()
	r.mu.Lock()
	paused = ts.paused
	r.mu.Unlock()
	api.mu.Lock()
	defer api.mu.Unlock()
	if !paused || len(api.grows) != 1 || api.grows[0].Path != "api/main.go" {
		t.Fatalf("paused %v grows %+v", paused, api.grows)
	}
}

// Without shared servers, auto puts Postgres and MinIO in containers; the
// services get their in-namespace hosts.
func TestDataContainers(t *testing.T) {
	r, api, rt, pg, mn := dataRunner(t, func(c *config.Config) {
		withPostgres(c)
		c.Data.MinIO = &config.MinIO{}
	})
	r.opt.Postgres, r.opt.MinIO, r.pgMajor, r.pgExts, r.minioOK = nil, nil, 0, nil, false
	var pgURL, minioEP, minioSecret string
	closed := false
	r.newPG = func(_ context.Context, u string) (data.Postgres, func(), error) {
		pgURL = u
		return pg, func() { closed = true }, nil
	}
	r.newMinIO = func(ep, ak, sk string) (data.MinIO, error) {
		minioEP, minioSecret = ep, sk
		return mn, nil
	}
	rt.ready = true
	r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
	setJob(rt, job(t, rt, taskID, "pgtpl-").Name, runtime.JobStatus{Done: true})
	waitState(t, api, taskID, "ready")

	ns := runtime.Namespace(inst, taskID)
	rt.mu.Lock()
	s := rt.last[ns]
	rt.mu.Unlock()
	svc := map[string]runtime.Service{}
	for _, x := range s.Services {
		svc[x.Name] = x
	}
	p, m := svc["postgres"], svc["minio"]
	if p.Image != "postgres:17-bookworm" || !p.NoCode || p.Port != 5432 || p.MemoryMiB != 512 ||
		p.Env["POSTGRES_PASSWORD"] != runnerapi.Derive(key, "postgres-admin") || p.Env["PGDATA"] != "/tmp/pgdata" {
		t.Fatalf("postgres %+v", p)
	}
	if m.Image != DefaultMinIOImage || !m.NoCode || m.Port != 9000 || m.MemoryMiB != 256 ||
		m.Env["MINIO_ROOT_USER"] != "slroot" || m.Env["MINIO_ROOT_PASSWORD"] != minioSecret || len(minioSecret) != 40 {
		t.Fatalf("minio %+v", m)
	}
	if !strings.Contains(pgURL, "@postgres."+ns+".svc:5432/") || minioEP != "minio."+ns+".svc:9000" || !closed {
		t.Fatalf("admin url %q, minio %q, pool closed %v", pgURL, minioEP, closed)
	}
	r.mu.Lock()
	v := r.states[taskID].gen.values
	r.mu.Unlock()
	if v.Postgres == nil || v.Postgres.Host != "postgres" || v.Postgres.Port != 5432 || v.MinIO == nil || v.MinIO.Endpoint != "minio:9000" || v.MinIO.Secure {
		t.Fatalf("values %+v %+v", v.Postgres, v.MinIO)
	}
	// The choices were reported once, with why.
	api.mu.Lock()
	var choices [][]runnerapi.Choice
	for _, rep := range api.byTask[taskID] {
		if len(rep.Choices) > 0 {
			choices = append(choices, rep.Choices)
		}
	}
	api.mu.Unlock()
	if len(choices) != 1 || len(choices[0]) != 3 || choices[0][1].Mode != runnerapi.ModeContainer || choices[0][1].Reason != "this runner has no shared Postgres" {
		t.Fatalf("choices %+v", choices)
	}
	// Container data is not in the cleanup ledger.
	if _, ok := r.ledger.get(taskID, runnerapi.ResourceDatabase, data.TaskDatabase(inst, taskID)); ok {
		t.Fatal("container database in the ledger")
	}
}

// With shared servers the database, bucket and login are recorded.
func TestSharedDataInLedger(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, func(c *config.Config) { c.Data.MinIO = &config.MinIO{} })
	rt.ready = true
	r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{branchTask(taskID, "main", commit, 2)}})
	waitState(t, api, taskID, "ready")
	for kind, name := range map[string]string{
		runnerapi.ResourceBucket: data.TaskBucket(inst, taskID), runnerapi.ResourceLogin: data.TaskAccessKey(inst, taskID),
	} {
		if e, ok := r.ledger.get(taskID, kind, name); !ok || e.State != runnerapi.ResourceCreated || !e.Shared {
			t.Errorf("%s %+v", kind, e)
		}
	}
}

func TestDiskCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		kib    string
		failed string
		used   int
	}{
		"within": {kib: "1025\t/code\n", used: 2},
		"over": {kib: "6000000\t/code\n",
			failed: "The task's files use 5860 MiB, more than its 5120 MiB code volume. Raise disk in its settings or delete files."},
	} {
		t.Run(name, func(t *testing.T) {
			r, api, rt := setup(t, repo(t, goodYAML))
			rt.ready = true
			ctx := testCtx(t)
			tk := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 2, hash(goodYAML))
			feed(t, r, ctx, tk)
			waitState(t, api, taskID, "ready")
			var where string
			rt.exec = func(_ context.Context, ns, svc string, e runtime.Exec) (int, error) {
				where = ns + "/" + svc + " " + strings.Join(e.Command, " ")
				_, _ = io.WriteString(e.Stdout, tc.kib)
				return 0, nil
			}
			r.mu.Lock()
			r.diskDue[taskID] = true
			r.mu.Unlock()
			tk.State = runnerapi.StateReady
			feed(t, r, ctx, tk)
			if where != runtime.Namespace(inst, taskID)+"/web du -sk /code" {
				t.Fatalf("ran %q", where)
			}
			if tc.failed != "" {
				if rep := waitState(t, api, taskID, "failed"); rep.Detail != tc.failed {
					t.Fatalf("detail %q", rep.Detail)
				}
				return
			}
			api.mu.Lock()
			defer api.mu.Unlock()
			rs := api.byTask[taskID]
			if d := rs[len(rs)-1].DiskUsedMiB; d == nil || *d != tc.used {
				t.Fatalf("disk %v", d)
			}
		})
	}
}

func TestParseDu(t *testing.T) {
	for out, want := range map[string]int{"0\t/code\n": 0, "1\t/code": 1, "1024 /code": 1, "1025\t/code": 2} {
		if got, err := parseDu(out, 0); err != nil || got != want {
			t.Errorf("%q: %d %v", out, got, err)
		}
	}
	for _, out := range []string{"", "du: cannot read\n", "-5 /code"} {
		if _, err := parseDu(out, 1); err == nil {
			t.Errorf("%q parsed", out)
		}
	}
}

func TestLeftovers(t *testing.T) {
	r, _, rt, pg, _ := dataRunner(t, withPostgres)
	other := "22222222-2222-3333-4444-555555555555"
	pg.listedIDs = []string{taskID, other}
	rt.found = []runtime.Found{{Namespace: runtime.Namespace(inst, other), TaskID: other}}
	// A failed task: the pass repair kicks does nothing.
	r.latest[taskID] = task{Task: pollTask(runnerapi.StateFailed, runnerapi.DesiredRunning, 1), key: key}
	r.states[taskID] = &taskState{state: runnerapi.StateFailed, doneGen: 1}
	r.repair(testCtx(t))
	idle(t, r)
	want := []runnerapi.Leftover{
		{Kind: runnerapi.ResourceDatabase, Name: data.TaskDatabase(inst, other), TaskID: other},
		{Kind: runnerapi.ResourceNamespace, Name: runtime.Namespace(inst, other), TaskID: other},
	}
	req := r.pollRequest(5, 1)
	if fmt.Sprint(req.Leftovers) != fmt.Sprint(want) {
		t.Fatalf("leftovers %+v", req.Leftovers)
	}

	// A kind whose listing failed keeps its old entries; the rest are
	// replaced; the list is sorted and bounded.
	old := []runnerapi.Leftover{{Kind: "namespace", Name: "sl-x-old"}, {Kind: "bucket", Name: "b1"}}
	found := map[string][]runnerapi.Leftover{"namespace": {{Kind: "namespace", Name: "sl-x-new"}}, "bucket": nil}
	for i := range 150 {
		found["database"] = append(found["database"], runnerapi.Leftover{Kind: "database", Name: fmt.Sprintf("sl_x_%03d", 149-i)})
	}
	got := mergeLeftovers(old, found)
	if len(got) != runnerapi.MaxLeftovers || got[0].Name != "b1" || got[1].Name != "sl_x_000" || got[99].Name != "sl_x_098" {
		t.Fatalf("merged %v ... %v", got[:2], got[len(got)-1])
	}
	if got := mergeLeftovers(old, map[string][]runnerapi.Leftover{"namespace": {}, "bucket": {}}); len(got) != 0 || got == nil {
		t.Fatalf("cleared %v", got)
	}
}

func TestServersReport(t *testing.T) {
	r, _, _ := setup(t, nil)
	b, err := json.Marshal(r.pollRequest(5, 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`"postgres_major":0`, `"postgres_extensions":[]`, `"minio":false`, `"leftovers":[]`, `"task_memory_mib":4096`} {
		if !strings.Contains(string(b), s) {
			t.Errorf("poll %s lacks %s", b, s)
		}
	}
	d, _, _, pg, mn := dataRunner(t, withPostgres)
	d.pgMajor, d.pgExts, d.minioOK = 0, nil, false
	// The check fills them, extensions in byte order.
	if err := d.checkData(testCtx(t)); err != nil {
		t.Fatal(err)
	}
	_, _ = pg, mn
	if s := d.servers(); s.PostgresMajor != 17 || fmt.Sprint(s.PostgresExtensions) != "[pgcrypto uuid-ossp]" || !s.MinIO {
		t.Fatalf("servers %+v", s)
	}
}

// A shared setting the runner cannot honour fails the task with the
// plan's message.
func TestDataChoiceRefused(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, withPostgres)
	r.pgMajor = 18
	rt.ready = true
	tk := branchTask(taskID, "main", commit, 2)
	tk.Settings.Data.Postgres = runnerapi.DataShared
	r.handle(testCtx(t), runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{tk}})
	if rep := waitState(t, api, taskID, "failed"); rep.Detail != "cannot use the shared server: data.postgres.version is 17; the shared server runs 18" {
		t.Fatalf("detail %q", rep.Detail)
	}
}
