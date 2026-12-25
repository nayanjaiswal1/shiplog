package runner

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/claude"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const (
	projectID  = "7d3f1c2a-1111-4222-8333-944455556666"
	cloneToken = "ghs_clonetoken0123456789"
)

// TestMain also plays git: the bare cache tests put a copy of this test
// binary named git first on PATH (see fakeGit).
func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "git" {
		os.Exit(playGit())
	}
	os.Exit(m.Run())
}

// gitCall is one recorded git run.
type gitCall struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
	Dir  string   `json:"dir"`
}

// playGit records its arguments and environment next to itself, then acts
// as much of git as the bare cache uses: init, fetch (fails when a file
// named fail is there, echoing its auth header as real git might),
// rev-parse (the file commit) and archive (the file code.tar).
func playGit() int {
	self, err := os.Executable()
	if err != nil {
		return 2
	}
	dir := filepath.Dir(self)
	wd, _ := os.Getwd()
	b, _ := json.Marshal(gitCall{Args: os.Args[1:], Env: os.Environ(), Dir: wd})
	f, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 2
	}
	_, _ = f.Write(append(b, '\n'))
	f.Close()
	switch os.Args[1] {
	case "init":
		return boolCode(os.WriteFile("HEAD", []byte("ref: refs/heads/main\n"), 0o600) == nil)
	case "fetch":
		if _, err := os.Stat(filepath.Join(dir, "fail")); err == nil {
			for _, e := range os.Environ() {
				if strings.HasPrefix(e, "GIT_CONFIG_VALUE_") && strings.Contains(e, "Authorization") {
					_, _ = os.Stderr.WriteString("fatal: refused " + e + "\n")
				}
			}
			return 128
		}
		return 0
	case "rev-parse":
		c, _ := os.ReadFile(filepath.Join(dir, "commit"))
		_, _ = os.Stdout.Write(c)
		return 0
	case "archive":
		c, _ := os.ReadFile(filepath.Join(dir, "code.tar"))
		_, _ = os.Stdout.Write(c)
		return 0
	}
	return 1
}

func boolCode(ok bool) int {
	if ok {
		return 0
	}
	return 1
}

// fakeGit puts the playing git first (and alone) on PATH; code is a gzip
// archive whose tar it serves for any commit.
func fakeGit(t *testing.T, head string, code []byte) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	gitName := "git"
	if goruntime.GOOS == "windows" {
		gitName += ".exe" // the test binary is named *.test elsewhere
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, gitName), b, 0o700); err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(code))
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := io.ReadAll(zr)
	for name, body := range map[string][]byte{"commit": []byte(head + "\n"), "code.tar": plain} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("SHIPLOG_TEST_LEAK", "must-not-reach-git")
	return dir
}

func gitCalls(t *testing.T, dir string) []gitCall {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(dir, "calls.jsonl"))
	var out []gitCall
	for _, l := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var c gitCall
		if len(l) > 0 && json.Unmarshal(l, &c) == nil {
			out = append(out, c)
		}
	}
	return out
}

// m6 is the fake API's milestone 6 part: the clone token endpoint.
type m6 struct {
	cloneNoApp    bool
	lostNamespace int // reports with a namespace stored, then answered 500
	cloneReqs     []runnerapi.CloneTokenRequest
}

func (f *fakeAPI) serveM6(w http.ResponseWriter, r *http.Request) {
	var req runnerapi.CloneTokenRequest
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.cloneReqs = append(f.cloneReqs, req)
	noApp := f.cloneNoApp
	f.mu.Unlock()
	if noApp {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":"Install the GitHub App.","code":"no_app"}`)
		return
	}
	_ = json.NewEncoder(w).Encode(runnerapi.CloneToken{Token: cloneToken, Username: "x-access-token",
		Remote: "https://github.com/" + req.Repo + ".git", ExpiresAt: time.Now().Add(time.Hour)})
}

func withRepoCache(t *testing.T, r *Runner) {
	t.Helper()
	c, err := newRepoCache(r.opt.DataDir, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	r.repos = c
}

// The bare cache serves the task's code; the clone token reaches git only
// through its environment, which holds nothing else of the runner's.
func TestRepoCacheTokenOnlyInEnv(t *testing.T) {
	code := repo(t, goodYAML)
	r, api, _ := setup(t, nil) // PathCode serves nothing: the code must come from the cache
	dir := fakeGit(t, commit, code)
	withRepoCache(t, r)
	ctx := testCtx(t)
	tk := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1)
	tk.Project = projectID
	feed(t, r, ctx, tk)
	if rep := api.last(); rep.State != runnerapi.StateNeedsApproval || rep.Config == nil || rep.Config.Body != goodYAML {
		t.Fatalf("last report %+v", rep)
	}
	if api.codeGets != 0 || len(api.cloneReqs) != 1 || api.cloneReqs[0] != (runnerapi.CloneTokenRequest{Project: projectID, Repo: "owner/repo"}) {
		t.Fatalf("code gets %d, clone requests %+v", api.codeGets, api.cloneReqs)
	}
	header := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+cloneToken))
	calls := gitCalls(t, dir)
	var verbs []string
	for _, c := range calls {
		verbs = append(verbs, c.Args[0])
		args, env := strings.Join(c.Args, " "), strings.Join(c.Env, "\n")
		if strings.Contains(args, cloneToken) || strings.Contains(args, "Basic") || strings.Contains(env, "must-not-reach-git") {
			t.Fatalf("%s: token in argv or the runner's env passed on: %q", c.Args[0], args)
		}
		for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "protocol.allow", "=never", "protocol.https.allow", "core.hooksPath"} {
			if !strings.Contains(env, want) {
				t.Fatalf("%s: env lacks %q:\n%s", c.Args[0], want, env)
			}
		}
		if (c.Args[0] == "fetch") != strings.Contains(env, header) {
			t.Fatalf("%s: auth header only for the fetch:\n%s", c.Args[0], env)
		}
		home := ""
		for _, e := range c.Env {
			if v, ok := strings.CutPrefix(e, "HOME="); ok {
				home = v
			}
		}
		if home == "" || home == os.Getenv("HOME") || !strings.HasPrefix(home, r.opt.DataDir) {
			t.Fatalf("%s: HOME %q is not a fresh dir in the data dir", c.Args[0], home)
		}
		if !strings.HasSuffix(filepath.ToSlash(c.Dir), "repos/"+projectID+"/owner__repo.git") {
			t.Fatalf("%s ran in %s", c.Args[0], c.Dir)
		}
	}
	if !equal(verbs, []string{"init", "fetch", "rev-parse", "archive"}) {
		t.Fatalf("git calls %v", verbs)
	}
	if f := calls[1].Args; !slices.Contains(f, "--depth=1") || !slices.Contains(f, "--no-tags") || f[len(f)-2] != "https://github.com/owner/repo.git" || f[len(f)-1] != commit {
		t.Fatalf("fetch %v", f)
	}
	if a := calls[3].Args; !slices.Contains(a, "--prefix=repo-0123456/") || a[len(a)-1] != commit {
		t.Fatalf("archive %v", a)
	}
}

// Without the GitHub App, on a failed fetch and for a fork PR the code
// comes from PathCode with an info event; a failed fetch's error is
// logged without the token.
func TestRepoCacheFallback(t *testing.T) {
	for name, tc := range map[string]struct {
		noApp, fail, fork bool
		reason            string
	}{
		"no app":       {noApp: true, reason: "the workspace has no GitHub App"},
		"fetch failed": {fail: true, reason: "the fetch failed"},
		"fork":         {fork: true, reason: "a fork PR"},
	} {
		t.Run(name, func(t *testing.T) {
			r, api, _ := setup(t, repo(t, goodYAML))
			dir := fakeGit(t, commit, repo(t, goodYAML))
			if tc.fail {
				if err := os.WriteFile(filepath.Join(dir, "fail"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var logs bytes.Buffer
			var logMu sync.Mutex
			r.log = slog.New(slog.NewTextHandler(&lockedWriter{w: &logs, mu: &logMu}, nil))
			withRepoCache(t, r)
			api.cloneNoApp = tc.noApp
			tk := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1)
			tk.Project, tk.Fork = projectID, tc.fork
			feed(t, r, testCtx(t), tk)
			if s := api.states(); s[len(s)-1] != runnerapi.StateNeedsApproval || api.codeGets != 1 {
				t.Fatalf("states %v, code gets %d", s, api.codeGets)
			}
			found := false
			for _, rep := range api.changes() {
				for _, ev := range rep.Events {
					found = found || (ev.Level == "info" && ev.Message == "Code downloaded from GitHub's archive (no repo cache: "+tc.reason+")")
				}
			}
			if !found {
				t.Fatalf("no info event in %+v", api.changes())
			}
			if tc.fork && len(api.cloneReqs) != 0 {
				t.Fatal("a fork PR asked for a clone token")
			}
			logMu.Lock()
			out := logs.String()
			logMu.Unlock()
			if strings.Contains(out, cloneToken) || strings.Contains(out, base64.StdEncoding.EncodeToString([]byte("x-access-token:"+cloneToken))) {
				t.Fatalf("token in the log: %s", out)
			}
			if tc.fail && !strings.Contains(out, "[redacted]") {
				t.Fatalf("the fetch error was not logged redacted: %s", out)
			}
		})
	}
}

type lockedWriter struct {
	w  io.Writer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// readyTask is a runner with taskID ready.
func readyTask(t *testing.T) (*Runner, *fakeAPI, *fakeRuntime, context.Context) {
	t.Helper()
	r, api, rt := setup(t, repo(t, goodYAML))
	rt.ready = true
	ctx := testCtx(t)
	feed(t, r, ctx, pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(goodYAML)))
	if s := api.states(); s[len(s)-1] != runnerapi.StateReady {
		t.Fatalf("states %v", s)
	}
	return r, api, rt, ctx
}

// idleFor moves the task's idle clock back by d and runs a pass.
func idleFor(t *testing.T, r *Runner, ctx context.Context, d time.Duration) {
	t.Helper()
	idle(t, r)
	r.mu.Lock()
	r.states[taskID].idleFrom = time.Now().Add(-d)
	r.mu.Unlock()
	r.kick(ctx, taskID)
	idle(t, r)
}

func lastSpec(rt *fakeRuntime, ns string) runtime.Spec {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.last[ns]
}

func TestSleepAndWake(t *testing.T) {
	r, api, rt, ctx := readyTask(t)
	ns := runtime.Namespace(inst, taskID)
	if ev := api.last().Events[0].Message; !strings.HasPrefix(ev, "Ready in ") || !strings.HasSuffix(ev, " s (new workspace)") {
		t.Fatalf("ready event %q", ev)
	}
	// A visit 10 minutes ago keeps it up; 29 minutes idle is not enough.
	r.opt.Routes.Visit(host)
	idleFor(t, r, ctx, time.Hour)
	idleFor(t, r, ctx, 29*time.Minute)
	if s := api.last().State; s != runnerapi.StateReady || lastSpec(rt, ns).Asleep {
		t.Fatalf("slept early: %s", s)
	}
	r.opt.Routes.Remove(host) // forget the visit (the route comes back on the next pass)
	idleFor(t, r, ctx, 31*time.Minute)
	rep := api.last()
	if rep.State != runnerapi.StateAsleep || rep.Detail != "" || rep.Events[0].Message != "Asleep after 30 minutes without a visit" {
		t.Fatalf("not asleep: %+v", rep)
	}
	if !lastSpec(rt, ns).Asleep {
		t.Fatal("Ensure without Asleep")
	}
	if route, ok := r.opt.Routes.Lookup(host); !ok || !route.Asleep {
		t.Fatalf("route %+v", route)
	}
	// A later pass changes nothing.
	n := len(api.changes())
	r.kick(ctx, taskID)
	idle(t, r)
	if len(api.changes()) != n {
		t.Fatalf("an asleep pass reported: %+v", api.changes()[n:])
	}

	// A page load: the proxy's wake hook.
	r.listenWake(ctx)
	r.wakeHost(host)
	eventually(t, "awake", func() bool { return api.last().State == runnerapi.StateReady })
	ch := api.changes()
	waking := ch[len(ch)-2]
	if waking.State != runnerapi.StateAsleep || waking.Detail != runnerapi.WakingDetail {
		t.Fatalf("no waking report: %+v", waking)
	}
	if ev := ch[len(ch)-1].Events[0].Message; !strings.HasPrefix(ev, "Awake again in ") {
		t.Fatalf("ready event %q", ev)
	}
	if lastSpec(rt, ns).Asleep {
		t.Fatal("still scaled down")
	}
	if route, _ := r.opt.Routes.Lookup(host); route.Asleep {
		t.Fatal("route still asleep")
	}
}

// A message, a push or a running Job keeps a ready task up; a queued
// message or a push wakes an asleep one.
func TestSleepWaits(t *testing.T) {
	r, _, _, ctx := readyTask(t)
	idle(t, r)
	r.mu.Lock()
	base, ts := r.latest[taskID], r.states[taskID]
	r.mu.Unlock()
	msg := base
	msg.Agent = &runnerapi.AgentTask{Provider: "claude", Messages: []runnerapi.AgentMessage{queued(1, "go")}}
	push := base
	push.Push = &runnerapi.PushRequest{ID: 1, Status: runnerapi.PushQueued}
	for name, tc := range map[string]struct {
		tk   task
		jobs []runtime.Job
	}{
		"message": {tk: msg},
		"push":    {tk: push},
		"job":     {tk: base, jobs: []runtime.Job{{Name: "pgtpl-x"}}},
	} {
		ts.jobs, ts.idleFrom = tc.jobs, time.Now().Add(-time.Hour)
		r.maybeSleep(ctx, tc.tk, ts)
		if ts.asleep {
			t.Fatalf("%s: slept", name)
		}
		if name != "job" && !r.wakeWanted(tc.tk, ts) {
			t.Fatalf("%s: does not wake", name)
		}
	}
	ts.jobs = nil
	if r.wakeWanted(base, ts) {
		t.Fatal("wakes without a reason")
	}
}

func TestRestartKeepsAsleep(t *testing.T) {
	r, api, rt, ctx := readyTask(t)
	idleFor(t, r, ctx, time.Hour)
	if api.last().State != runnerapi.StateAsleep {
		t.Fatal("not asleep")
	}
	r2 := restart(t, r, rt)
	n := len(api.changes())
	asleep := pollTask(runnerapi.StateAsleep, runnerapi.DesiredRunning, 1, hash(goodYAML))
	feed(t, r2, ctx, asleep)
	for _, rep := range api.changes()[n:] {
		if rep.State != runnerapi.StateAsleep || rep.Detail != "" {
			t.Fatalf("restart reported %+v", rep)
		}
	}
	if !lastSpec(rt, runtime.Namespace(inst, taskID)).Asleep {
		t.Fatal("the restart woke it")
	}
	if route, ok := r2.opt.Routes.Lookup(host); !ok || !route.Asleep {
		t.Fatalf("route %+v", route)
	}
}

// A request through a UI task's backend route wakes its sleeping backend;
// a request to an awake one counts as its visit.
func TestBackendRouteWakes(t *testing.T) {
	r, srv, base := backendRoute(t)
	b := r.latest[taskB]
	b.PreviewHost = "2-api-abcdefghij"
	r.latest[taskB] = b
	res, err := http.Get(srv.URL + base + "/api/x")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || r.opt.Routes.LastVisit(b.PreviewHost).IsZero() {
		t.Fatalf("awake backend: %d, visit %v", res.StatusCode, r.opt.Routes.LastVisit(b.PreviewHost))
	}
	r.mu.Lock()
	r.states[taskB].shown = runnerapi.StateAsleep
	r.mu.Unlock()
	res, err = http.Get(srv.URL + base + "/api/x")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	r.mu.Lock()
	woke := r.states[taskB].wakeReq
	r.mu.Unlock()
	if res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Retry-After") != "3" || !strings.Contains(string(body), "asleep") || !woke {
		t.Fatalf("asleep backend: %d %q wake %v", res.StatusCode, body, woke)
	}
}

// otherAgent is a second provider with its own gateway variable and path.
type otherAgent struct{ coding.Agent }

func (o otherAgent) Upstream() coding.Upstream {
	u := o.Agent.Upstream()
	u.BaseURLEnv, u.BaseURLPath = "OPENAI_BASE_URL", "/v1"
	return u
}

func TestAgentEnvHoldsEveryAgent(t *testing.T) {
	r, _, _ := setup(t, nil)
	r.opt.Agents = map[string]coding.Agent{"claude": claude.New("https://x"), "codex": otherAgent{claude.New("https://x")}}
	r.opt.GatewayBase = "http://gw:8083"
	env := r.agentSvc().Env
	if len(env) != 2 || env["ANTHROPIC_BASE_URL"] != "http://gw:8083" || env["OPENAI_BASE_URL"] != "http://gw:8083/v1" {
		t.Fatalf("env %v", env)
	}
}

// A switched agent starts a new session with the handover after the
// rules; its next message resumes its own session.
func TestSwitchResetsSession(t *testing.T) {
	e := setupAgent(t)
	ctx := testCtx(t)
	e.r.opt.Agents["claude2"] = e.r.opt.Agents["claude"]
	sess := 0
	e.cli.do = func(_ context.Context, pass string, out io.Writer) int {
		sess++
		id := "sess-" + string(rune('0'+sess))
		lines(out, initLine(id), resultLine("ok", false, id))
		return 0
	}
	feed(t, e.r, ctx, agentTask(2, ref(1), queued(1, "one")))
	eventually(t, "first turn", func() bool { return equal(e.api.statuses("1"), []string{"running", "done"}) })
	sw := agentTask(3, ref(1), runnerapi.AgentMessage{ID: 1, Body: "one", Status: runnerapi.MessageDone}, queued(2, "two"))
	sw.Agent.Provider = "claude2"
	sw.Agent.Messages[1].Handover = "HANDOVER-NOTE"
	feed(t, e.r, ctx, sw)
	eventually(t, "second turn", func() bool { return equal(e.api.statuses("2"), []string{"running", "done"}) })
	sw.Agent.Messages = append(sw.Agent.Messages[:1], runnerapi.AgentMessage{ID: 2, Body: "two", Status: runnerapi.MessageDone}, queued(3, "three"))
	feed(t, e.r, ctx, sw)
	eventually(t, "third turn", func() bool { return equal(e.api.statuses("3"), []string{"running", "done"}) })
	e.cli.mu.Lock()
	defer e.cli.mu.Unlock()
	two, three := strings.Join(e.cli.cmds[1], " ")+e.cli.ins[1], strings.Join(e.cli.cmds[2], " ")+e.cli.ins[2]
	if strings.Contains(two, "--resume") || !strings.Contains(two, "HANDOVER-NOTE") {
		t.Fatalf("switched turn %q", two)
	}
	if !strings.Contains(three, "--resume") || !strings.Contains(three, "sess-2") || strings.Contains(three, "HANDOVER-NOTE") {
		t.Fatalf("next turn %q", three)
	}
}

// poolRunner is a runner with the bare cache, a pool of one per target and
// a target for projectID at commit.
func poolRunner(t *testing.T) (*Runner, *fakeAPI, *fakeRuntime, context.Context, runnerapi.PoolTarget) {
	t.Helper()
	e := setupAgent(t)
	fakeGit(t, commit, repo(t, goodYAML))
	withRepoCache(t, e.r)
	e.r.opt.PoolSize, e.r.opt.PoolMax = 1, 4
	tg := runnerapi.PoolTarget{Project: projectID, Repo: "owner/repo", BaseBranch: "main", ApprovedConfigs: []string{hash(goodYAML)},
		Settings: pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1).Settings}
	return e.r, e.api, e.rt, testCtx(t), tg
}

func feedPool(t *testing.T, r *Runner, ctx context.Context, pool []runnerapi.PoolTarget, tasks ...runnerapi.Task) {
	t.Helper()
	if tasks == nil {
		tasks = []runnerapi.Task{}
	}
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: tasks, Pool: pool})
	idle(t, r)
}

// waitPool waits for n waiting workspaces, all ready when ready is set.
func waitPool(t *testing.T, r *Runner, ctx context.Context, n int, ready bool) []*workspace {
	t.Helper()
	var out []*workspace
	eventually(t, "the pool", func() bool {
		r.mu.Lock()
		out = out[:0]
		for _, w := range r.pool {
			if !ready || w.ready {
				out = append(out, w)
			}
		}
		done := len(out) == n && len(r.pool) == n && !r.poolBusy
		r.mu.Unlock()
		if !done {
			r.poolSoon(ctx)
		}
		return done
	})

	return out
}

func agentPoolTask(id string) runnerapi.Task {
	tk := agentTask(1, ref(1))
	tk.ID, tk.State, tk.PreviewHost = id, runnerapi.StateQueued, "h"+id[:8]
	tk.Project, tk.Ref, tk.BaseBranch = projectID, "main", "main"
	return tk
}

func TestPoolWorkspace(t *testing.T) {
	r, api, rt, ctx, tg := poolRunner(t)
	feedPool(t, r, ctx, []runnerapi.PoolTarget{tg})
	ws := waitPool(t, r, ctx, 1, true)[0]
	s := lastSpec(rt, ws.ns)
	// Only the agent service with the gateway address: no secret, pass,
	// data value, route or Job.
	if s.Pool != projectID || s.TaskID != "" || !strings.HasPrefix(s.Namespace, "sl-"+inst+"-w") || s.CodeVersion != commit ||
		s.PreparedURL != "" || len(s.Jobs) != 0 || len(s.Services) != 1 || s.Services[0].Name != agentService ||
		len(s.Services[0].Env) != 1 || s.Services[0].Env["ANTHROPIC_BASE_URL"] != r.opt.GatewayBase {
		t.Fatalf("pool spec %+v", s)
	}
	res := httptest.NewRecorder()
	r.CodeHandler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, strings.TrimPrefix(s.CodeURL, r.opt.CodeBase), nil))
	if res.Code != http.StatusOK || checkArchive(res.Body) != nil {
		t.Fatalf("pool code: %d", res.Code)
	}
	r.mu.Lock()
	rep := r.cacheReport()
	r.mu.Unlock()
	if len(rep.Pool) != 1 || rep.Pool[0] != (runnerapi.PoolWorkspace{Project: projectID, Commit: commit, Ready: true}) || !runnerapi.ValidCacheReport(rep) {
		t.Fatalf("cache report %+v", rep)
	}

	// Refused: a fork, another ref, another disk size.
	for name, mod := range map[string]func(*runnerapi.Task){
		"fork":      func(tk *runnerapi.Task) { tk.Fork = true },
		"other ref": func(tk *runnerapi.Task) { tk.Ref = "feature" },
		"disk":      func(tk *runnerapi.Task) { tk.Settings.DiskMiB *= 2 },
	} {
		tk := agentPoolTask(taskB)
		mod(&tk)
		tk.ApprovedConfigs = []string{}
		feedPool(t, r, ctx, []runnerapi.PoolTarget{tg}, tk)
		if rep := lastState(api, taskB); rep.State != runnerapi.StateNeedsApproval || api.byTask[taskB][0].Namespace != "" {
			t.Fatalf("%s: %+v", name, api.byTask[taskB])
		}
		r.mu.Lock()
		n := len(r.pool)
		r.mu.Unlock()
		if n != 1 {
			t.Fatalf("%s: workspace taken", name)
		}
		feedPool(t, r, ctx, []runnerapi.PoolTarget{tg})
		api.mu.Lock()
		delete(api.byTask, taskB)
		api.mu.Unlock()
	}

	// Taken: preparing with the namespace is reported, and recorded,
	// before Ensure touches it.
	var atEnsure []runnerapi.StateReport
	var recorded bool
	rt.mu.Lock()
	rt.onEnsure = func(s runtime.Spec) {
		if s.TaskID == taskID && atEnsure == nil {
			api.mu.Lock()
			atEnsure = slices.Clone(api.byTask[taskID])
			api.mu.Unlock()
			_, recorded = r.ledger.get(taskID, runnerapi.ResourceNamespace, ws.ns)
		}
	}
	rt.mu.Unlock()
	feedPool(t, r, ctx, []runnerapi.PoolTarget{tg}, agentPoolTask(taskID))
	waitState(t, api, taskID, runnerapi.StateReady)
	if len(atEnsure) == 0 || atEnsure[0].State != runnerapi.StatePreparing || atEnsure[0].Namespace != ws.ns || !recorded {
		t.Fatalf("reports before Ensure %+v, recorded %v", atEnsure, recorded)
	}
	s = lastSpec(rt, ws.ns)
	if s.TaskID != taskID || s.Pool != "" || s.CodeVersion != commit || !strings.Contains(s.CodeURL, "/code/"+taskID+"/") {
		t.Fatalf("taken spec %+v", s)
	}
	if ev := lastState(api, taskID).Events[0].Message; !strings.HasSuffix(ev, " s (waiting workspace)") {
		t.Fatalf("ready event %q", ev)
	}
	if _, ok := rt.last[runtime.Namespace(inst, taskID)]; ok {
		t.Fatal("its own namespace was made too")
	}
	// A new one replaces it.
	if w := waitPool(t, r, ctx, 1, false)[0]; w.ns == ws.ns {
		t.Fatal("the taken workspace is still in the pool")
	}
}

// Before a task would pass the memory cap, waiting workspaces go.
func TestPoolEvictedForMemory(t *testing.T) {
	r, _, rt, ctx, tg := poolRunner(t)
	r.opt.MaxMemoryMiB = 4096 + 512 // one task, or one workspace (1024)
	feedPool(t, r, ctx, []runnerapi.PoolTarget{tg})
	ws := waitPool(t, r, ctx, 1, false)[0]
	tk := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1) // not a pool task
	feedPool(t, r, ctx, []runnerapi.PoolTarget{tg}, tk)
	waitPool(t, r, ctx, 0, false)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !slices.Contains(rt.deletes, ws.ns) {
		t.Fatalf("deletes %v", rt.deletes)
	}
}

// Repair deletes a waiting workspace it does not hold, keeps its own, and
// still only shows unknown task namespaces as leftovers.
func TestRepairPool(t *testing.T) {
	r, _, rt, ctx, tg := poolRunner(t)
	feedPool(t, r, ctx, []runnerapi.PoolTarget{tg})
	ws := waitPool(t, r, ctx, 1, false)[0]
	other := "22222222-2222-3333-4444-555555555555"
	stray := "sl-" + inst + "-wstraystraystraystraystraystrays"
	rt.mu.Lock()
	rt.found = append(rt.found, runtime.Found{Namespace: stray, Pool: projectID},
		runtime.Found{Namespace: runtime.Namespace(inst, other), TaskID: other})
	rt.mu.Unlock()
	r.repair(ctx)
	idle(t, r)
	rt.mu.Lock()
	deletes := slices.Clone(rt.deletes)
	rt.mu.Unlock()
	if !equal(deletes, []string{stray}) {
		t.Fatalf("deletes %v (own workspace %s)", deletes, ws.ns)
	}
	req := r.pollRequest(5, 1)
	if len(req.Leftovers) != 1 || req.Leftovers[0].Name != runtime.Namespace(inst, other) {
		t.Fatalf("leftovers %+v", req.Leftovers)
	}
}

// A project image older than the max age is rebuilt by a later task; the
// old archive serves until the new one passes the upload check.
func TestImageRefresh(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, withPrepare)
	rt.ready = true
	ctx := testCtx(t)
	first := branchTask(taskID, "main", commit, 2)
	first.Project = projectID
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{first}})
	finishPrepare(t, r, rt, taskID)
	waitState(t, api, taskID, runnerapi.StateReady)
	if ev := lastState(api, taskID).Events[0].Message; !strings.HasSuffix(ev, "(new workspace; project image built)") {
		t.Fatalf("ready event %q", ev)
	}
	r.mu.Lock()
	path := r.prepared[taskID]
	imgs := r.cacheReport().Images
	r.mu.Unlock()
	if len(imgs) != 1 || imgs[0].Project != projectID || imgs[0].Rebuilding || len(imgs[0].Key) != 12 {
		t.Fatalf("images %+v", imgs)
	}
	old, _ := os.ReadFile(path)
	age := func(d time.Duration) {
		b, _ := json.Marshal(imageMeta{Project: projectID, BuiltAt: time.Now().Add(-d)})
		if err := os.WriteFile(metaPath(path), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	age(200 * time.Hour)

	// A second task reuses it and rebuilds it beside its services.
	second := branchTask(taskB, "main", commit, 2)
	second.Project = projectID
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{first, second}})
	j := job(t, rt, taskB, "prepare-")
	if !strings.HasSuffix(j.Name, "-r") || j.SecretEnv["KIT"] != secretVal {
		t.Fatalf("refresh job %+v", j)
	}
	if ev := waitState(t, api, taskB, runnerapi.StateReady).Events[0].Message; !strings.HasSuffix(ev, "project image reused)") {
		t.Fatalf("ready event %q", ev)
	}
	r.mu.Lock()
	rebuilding := r.cacheReport().Images[0].Rebuilding
	r.mu.Unlock()
	if !rebuilding {
		t.Fatal("not reported rebuilding")
	}
	// A refused upload and a failed Job keep the old archive.
	if res := postUpload(t, r, taskB, prepared(t, secretVal)); res.Code == http.StatusNoContent {
		t.Fatal("upload with a secret accepted")
	}
	setJob(rt, j.Name, runtime.JobStatus{Failed: true, Message: "boom"})
	jobGone(t, rt, taskB, j.Name)
	if now, _ := os.ReadFile(path); !bytes.Equal(now, old) {
		t.Fatal("old archive replaced by a failed refresh")
	}

	// The retry hour passed: the next task's refresh replaces it.
	r.mu.Lock()
	clear(r.refreshBad)
	r.mu.Unlock()
	// The fake keys Job status by name only; the third task's Job has the
	// same name in its own namespace, so it must not inherit "boom".
	setJob(rt, j.Name, runtime.JobStatus{})
	third := branchTask("2b6f2a43-6f7e-4a52-9b1c-0d2e3f405162", "main", commit, 2)
	third.Project = projectID
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{first, second, third}})
	j = job(t, rt, third.ID, "prepare-")
	if res := postUpload(t, r, third.ID, prepared(t, "new")); res.Code != http.StatusNoContent {
		t.Fatalf("upload %d %s", res.Code, res.Body.String())
	}
	setJob(rt, j.Name, runtime.JobStatus{Done: true})
	jobGone(t, rt, third.ID, j.Name)
	if now, _ := os.ReadFile(path); !bytes.Equal(now, prepared(t, "new")) {
		t.Fatal("not replaced")
	}
	if m, ok := readMeta(path); !ok || time.Since(m.BuiltAt) > time.Minute {
		t.Fatalf("meta %+v", m)
	}
}

// A waking task keeps serving the waking page until its services are
// ready: the route goes back to forwarding only with the ready report.
func TestWakingRouteWaitsForReady(t *testing.T) {
	r, api, rt, ctx := readyTask(t)
	idleFor(t, r, ctx, time.Hour)
	if api.last().State != runnerapi.StateAsleep {
		t.Fatal("not asleep")
	}
	var n int
	rt.mu.Lock()
	rt.ready, n = false, rt.statuses
	rt.mu.Unlock()
	r.listenWake(ctx)
	r.wakeHost(host)
	// The pass has scaled up, put the route and read a not-ready status.
	eventually(t, "a status read after the wake", func() bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return rt.statuses > n && !rt.last[runtime.Namespace(inst, taskID)].Asleep
	})
	if rep := api.last(); rep.State != runnerapi.StateAsleep || rep.Detail != runnerapi.WakingDetail {
		t.Fatalf("not waking: %+v", rep)
	}
	if route, ok := r.opt.Routes.Lookup(host); !ok || !route.Asleep {
		t.Fatalf("a waking route forwards before ready: %+v", route)
	}
	rt.mu.Lock()
	rt.ready = true
	rt.mu.Unlock()
	r.kick(ctx, taskID)
	eventually(t, "awake", func() bool { return api.last().State == runnerapi.StateReady })
	idle(t, r)
	if route, _ := r.opt.Routes.Lookup(host); route.Asleep {
		t.Fatal("route still asleep after ready")
	}
}

// A UI-only task whose shared backend is asleep wakes it, rather than
// waiting for a backend-route request its unstarted services never make.
func TestUITaskWakesAsleepBackend(t *testing.T) {
	r, api, rt, _, _ := dataRunner(t, uiConfig)
	ctx := testCtx(t)
	rt.mu.Lock()
	rt.ready = true
	rt.mu.Unlock()
	b := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 2, hash(goodYAML))
	b.ID, b.Kind, b.Number, b.PreviewHost = taskB, runnerapi.KindBackend, 2, "2-web-backendxx"
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{b}})
	waitState(t, api, taskB, runnerapi.StateReady)
	idle(t, r)
	r.mu.Lock()
	r.states[taskB].idleFrom = time.Now().Add(-time.Hour)
	r.mu.Unlock()
	r.kick(ctx, taskB)
	waitState(t, api, taskB, runnerapi.StateAsleep)
	idle(t, r)

	ui := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 2, hash(goodYAML))
	ui.Settings.Type, ui.BackendID = runnerapi.TypeUI, taskB
	b.State = runnerapi.StateAsleep
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: []runnerapi.Task{ui, b}})
	waitState(t, api, taskB, runnerapi.StateReady)
	waitState(t, api, taskID, runnerapi.StateReady)
}

// A taken workspace whose report was stored but whose answer was lost is
// never given back to the pool: the same report is retried and the task
// goes on in that namespace, never in its own.
func TestPoolTakeReportLost(t *testing.T) {
	r, api, rt, ctx, tg := poolRunner(t)
	feedPool(t, r, ctx, []runnerapi.PoolTarget{tg})
	ws := waitPool(t, r, ctx, 1, true)[0]
	api.mu.Lock()
	api.lostNamespace = 1
	api.mu.Unlock()
	feedPool(t, r, ctx, []runnerapi.PoolTarget{tg}, agentPoolTask(taskID))
	waitState(t, api, taskID, runnerapi.StateReady)
	api.mu.Lock()
	var took []string
	for _, rep := range api.byTask[taskID] {
		if rep.Namespace != "" {
			took = append(took, rep.Namespace)
		}
	}
	api.mu.Unlock()
	if len(took) != 2 || took[0] != ws.ns || took[1] != ws.ns {
		t.Fatalf("namespace reports %v, want %s twice", took, ws.ns)
	}
	rt.mu.Lock()
	_, own := rt.last[runtime.Namespace(inst, taskID)]
	spec := rt.last[ws.ns]
	rt.mu.Unlock()
	if own || spec.TaskID != taskID {
		t.Fatalf("own namespace made %v; workspace spec %+v", own, spec)
	}
	r.mu.Lock()
	_, back := r.pool[ws.ns]
	r.mu.Unlock()
	if back {
		t.Fatal("the taken workspace went back to the pool")
	}
}
