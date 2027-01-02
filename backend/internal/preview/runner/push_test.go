package runner

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const (
	workHead   = "1111111111111111111111111111111111111111"
	pushedHead = "2222222222222222222222222222222222222222"
	baseCommit = "3333333333333333333333333333333333333333"
	bundleBody = "a git bundle"
	pushToken  = "ghs_pushtoken0123456789"
)

// m5 is the fake API's milestone 5 part (under fakeAPI.mu).
type m5 struct {
	works      []runnerapi.WorkReport
	pushes     []runnerapi.PushReport
	tokenCalls int
	tokenErr   int    // the token route answers it with tokenCode; 0 = a token
	tokenCode  string // the error envelope's code
}

func pushIDOf(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.PathValue("push"), 10, 64)
	return n
}

func (f *fakeAPI) serveM5(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/work"):
		var rep runnerapi.WorkReport
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil || !runnerapi.ValidWorkReport(rep) {
			http.Error(w, "bad work report", http.StatusBadRequest)
			return
		}
		f.works = append(f.works, rep)
	case strings.HasSuffix(r.URL.Path, "/token"):
		f.tokenCalls++
		if f.tokenErr != 0 {
			w.WriteHeader(f.tokenErr)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "The GitHub App cannot write to owner/repo.", "code": f.tokenCode})
			return
		}
		_ = json.NewEncoder(w).Encode(runnerapi.PushToken{Token: pushToken, Username: "x-access-token",
			Remote: "https://github.com/owner/repo.git", RevokeURL: "https://api.github.com/installation/token"})
		return
	default:
		var rep runnerapi.PushReport
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil || !runnerapi.ValidPushReport(rep) {
			http.Error(w, "bad push report", http.StatusBadRequest)
			return
		}
		f.pushes = append(f.pushes, rep)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeAPI) pushReports() []runnerapi.PushReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pushes)
}

func pushTask(status string) runnerapi.Task {
	t := agentTask(2, ref(1))
	t.Push = &runnerapi.PushRequest{ID: 7, Status: status, Branch: "shiplog/1-title", BaseCommit: baseCommit}
	return t
}

func (e agentEnv) lastJobs() []runtime.Job {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return slices.Clone(e.rt.last[runtime.Namespace(inst, taskID)].Jobs)
}

// noTokenInExecs fails when a token reached the agent container.
func (e agentEnv) noTokenInExecs(t *testing.T) {
	t.Helper()
	e.cli.mu.Lock()
	defer e.cli.mu.Unlock()
	for _, c := range append(slices.Clone(e.cli.gits), e.cli.cmds...) {
		if strings.Contains(strings.Join(c, " "), pushToken) {
			t.Fatalf("a token reached the agent container: %q", c)
		}
	}
	for _, in := range e.cli.ins {
		if strings.Contains(in, pushToken) {
			t.Fatal("a token reached the agent container's input")
		}
	}
}

func TestTurnCommitsWork(t *testing.T) {
	e := setupAgent(t)
	ctx := testCtx(t)
	e.cli.work = "3\t1\tsrc/b.go\x00-\t-\tlogo.png\x001\t0\tsrc/a.go\x00"
	e.cli.do = func(_ context.Context, _ string, out io.Writer) int {
		lines(out, initLine("sess-1"), resultLine("Done.", false, "sess-1"))
		return 0
	}
	poll(e.r, ctx, agentTask(2, ref(1), queued(1, "change the title")))
	eventually(t, "turn done", func() bool { return equal(e.api.statuses("1"), []string{"running", "done"}) })

	e.cli.mu.Lock()
	gits := slices.Clone(e.cli.gits)
	e.cli.mu.Unlock()
	want := [][]string{{"/code", "init", commit}, {"/code", "commit", commit, "shiplog: work after message 1"}}
	if len(gits) != 2 || !slices.Equal(gits[0], want[0]) || !slices.Equal(gits[1], want[1]) {
		t.Fatalf("git execs %q", gits)
	}
	e.api.mu.Lock()
	works := slices.Clone(e.api.works)
	e.api.mu.Unlock()
	wantChanges := []runnerapi.FileChange{{Path: "logo.png", Binary: true}, {Path: "src/a.go", Added: 1}, {Path: "src/b.go", Added: 3, Removed: 1}}
	if len(works) != 1 || works[0].Head != workHead || works[0].Truncated || !slices.Equal(works[0].Changes, wantChanges) {
		t.Fatalf("work reports %+v", works)
	}
	if note := e.r.agentNote(mustCheck(t, agentTask(2, ref(1))), nil); !strings.Contains(note, "never push") || strings.Contains(note, "You cannot push") {
		t.Fatalf("note %q", note)
	}
}

func mustCheck(t *testing.T, pt runnerapi.Task) task {
	t.Helper()
	v, err := check(pt)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPushJob(t *testing.T) {
	cases := map[string]struct {
		end        runtime.JobStatus
		want       runnerapi.PushReport
		wantDetail string // substring
	}{
		"done": {runtime.JobStatus{Done: true, Message: "shiplog-pushed " + pushedHead + " " + workHead + "\n"},
			runnerapi.PushReport{Status: runnerapi.PushDone, Head: pushedHead, WorkHead: workHead}, ""},
		"rejected": {runtime.JobStatus{Failed: true, ExitCode: pushExitRejected, Message: "The branch moved on; shiplog never force-pushes."},
			runnerapi.PushReport{Status: runnerapi.PushFailed, Reason: runnerapi.PushRejected}, "never force-pushes"},
		"empty": {runtime.JobStatus{Failed: true, ExitCode: pushExitEmpty, Message: "Nothing to push."},
			runnerapi.PushReport{Status: runnerapi.PushFailed, Reason: runnerapi.PushEmpty}, "Nothing to push."},
		"workflow": {runtime.JobStatus{Failed: true, ExitCode: pushExitWorkflow, Message: "remote: refusing\n.github/workflows/ci.yml"},
			runnerapi.PushReport{Status: runnerapi.PushFailed, Reason: runnerapi.PushWorkflow}, ".github/workflows/ci.yml"},
		"error redacted": {runtime.JobStatus{Failed: true, ExitCode: 1, Message: "fatal: https://x:" + pushToken + "@github.com refused"},
			runnerapi.PushReport{Status: runnerapi.PushFailed, Reason: runnerapi.PushError}, "[secret push token]"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := setupAgent(t)
			ctx := testCtx(t)
			poll(e.r, ctx, pushTask(runnerapi.PushQueued))

			var j runtime.Job
			eventually(t, "the push Job", func() bool {
				jobs := e.lastJobs()
				i := slices.IndexFunc(jobs, func(j runtime.Job) bool { return j.Name == "push-7" })
				if i >= 0 {
					j = jobs[i]
				}
				return i >= 0
			})
			bundleURL := e.r.opt.CodeBase + "/bundle/" + taskID + "/" + runnerapi.Derive(key, "bundle-7")
			if !j.NoCode || j.Image != "toolchain:test" || j.Run != pushScript || j.MemoryMiB != runtime.NoCodeMemoryMiB || j.TimeoutSecs != pushTimeout ||
				len(j.SecretEnv) != 1 || j.SecretEnv["PUSH_TOKEN"] != pushToken || j.Env["BUNDLE_URL"] != bundleURL ||
				j.Env["BRANCH"] != "shiplog/1-title" || j.Env["BASE_COMMIT"] != baseCommit || j.Env["REMOTE"] != "https://github.com/owner/repo.git" {
				t.Fatalf("push Job %+v", j)
			}
			for k, v := range j.Env {
				if strings.Contains(v, pushToken) {
					t.Fatalf("token in env %s", k)
				}
			}
			e.cli.mu.Lock()
			gits := slices.Clone(e.cli.gits)
			e.cli.mu.Unlock()
			if len(gits) != 2 || gits[0][1] != "commit" || gits[0][3] != "shiplog: work before push 7" || gits[1][1] != "bundle" {
				t.Fatalf("git execs %q", gits)
			}
			e.noTokenInExecs(t)

			// The bundle, only with its secret.
			srv := httptest.NewServer(e.r.CodeHandler())
			defer srv.Close()
			path := strings.TrimPrefix(bundleURL, e.r.opt.CodeBase)
			if code, body := get(t, srv.URL+path); code != 200 || body != bundleBody {
				t.Fatalf("bundle: %d %q", code, body)
			}
			if code, _ := get(t, srv.URL+"/bundle/"+taskID+"/"+runnerapi.Derive(key, "bundle-8")); code != http.StatusNotFound {
				t.Fatalf("another push's bundle: %d", code)
			}

			// A generation bump while the Job runs keeps it.
			e.rt.mu.Lock()
			e.rt.jobs["push-7"] = runtime.JobStatus{}
			e.rt.mu.Unlock()
			e.rt.mu.Lock()
			ensures := len(e.rt.ensured)
			e.rt.mu.Unlock()
			poll(e.r, ctx, func() runnerapi.Task { p := pushTask(runnerapi.PushRunning); p.Generation = 3; return p }())
			eventually(t, "the new generation", func() bool { e.rt.mu.Lock(); defer e.rt.mu.Unlock(); return len(e.rt.ensured) > ensures })
			if !slices.ContainsFunc(e.lastJobs(), func(j runtime.Job) bool { return j.Name == "push-7" }) {
				t.Fatal("a generation bump dropped the push Job")
			}

			e.rt.mu.Lock()
			e.rt.jobs["push-7"] = c.end
			e.rt.mu.Unlock()
			pt := pushTask(runnerapi.PushRunning)
			pt.Generation = 3
			poll(e.r, ctx, pt)
			eventually(t, "the push report", func() bool { return len(e.api.pushReports()) == 2 })
			reps := e.api.pushReports()
			if reps[0].Status != runnerapi.PushRunning {
				t.Fatalf("first report %+v", reps[0])
			}
			got := reps[1]
			if got.Status != c.want.Status || got.Reason != c.want.Reason || got.Head != c.want.Head || got.WorkHead != c.want.WorkHead ||
				!strings.Contains(got.Detail, c.wantDetail) || strings.Contains(got.Detail, pushToken) {
				t.Fatalf("report %+v", got)
			}
			if slices.ContainsFunc(e.lastJobs(), func(j runtime.Job) bool { return j.Name == "push-7" }) {
				t.Fatal("push Job left after its end")
			}
			if _, err := os.Stat(e.r.cache.bundlePath(taskID, 7)); !os.IsNotExist(err) {
				t.Fatalf("bundle left: %v", err)
			}
			if code, _ := get(t, srv.URL+path); code != http.StatusNotFound {
				t.Fatalf("bundle served after the push: %d", code)
			}
			// The poll still lists the push until the API saw the report:
			// it never runs twice.
			feed(t, e.r, ctx, pt)
			if n := len(e.api.pushReports()); n != 2 {
				t.Fatalf("%d push reports after the end", n)
			}
		})
	}
}

// poll hands the runner a poll answer without waiting for idle: a running
// push Job keeps its task rechecking.
func poll(r *Runner, ctx context.Context, tasks ...runnerapi.Task) {
	r.handle(ctx, runnerapi.PollResponse{Instance: inst, Tasks: tasks})
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestPushTokenRefused(t *testing.T) {
	for code, reason := range map[string]string{"app_permissions": runnerapi.PushPermission, "no_app": runnerapi.PushPermission, "stale": runnerapi.PushError} {
		t.Run(code, func(t *testing.T) {
			e := setupAgent(t)
			ctx := testCtx(t)
			e.api.tokenErr, e.api.tokenCode = http.StatusConflict, code
			poll(e.r, ctx, pushTask(runnerapi.PushQueued))
			eventually(t, "the push report", func() bool { return len(e.api.pushReports()) == 2 })
			got := e.api.pushReports()[1]
			if got.Status != runnerapi.PushFailed || got.Reason != reason || got.Detail != "The GitHub App cannot write to owner/repo." {
				t.Fatalf("report %+v", got)
			}
			if len(e.lastJobs()) != 0 {
				t.Fatal("a Job without a token")
			}
		})
	}
}

// After a restart, a push the API lists as running runs again from the
// bundle; an earlier Job of it goes first.
func TestPushRerunsAfterRestart(t *testing.T) {
	e := setupAgent(t)
	ctx := testCtx(t)
	ns := runtime.Namespace(inst, taskID)
	e.rt.mu.Lock()
	e.rt.last = map[string]runtime.Spec{ns: {Namespace: ns, Jobs: []runtime.Job{{Name: "push-7"}}}}
	e.rt.exists[ns] = true
	e.rt.jobs["push-7"] = runtime.JobStatus{Failed: true, ExitCode: 1, Message: "killed"}
	e.rt.mu.Unlock()
	poll(e.r, ctx, pushTask(runnerapi.PushRunning))
	eventually(t, "the push Job again", func() bool {
		jobs := e.lastJobs()
		return len(jobs) == 1 && jobs[0].Name == "push-7" && jobs[0].Run == pushScript
	})
	e.api.mu.Lock()
	calls := e.api.tokenCalls
	e.api.mu.Unlock()
	if calls != 1 || len(e.api.pushReports()) != 0 {
		t.Fatalf("token calls %d, reports %+v", calls, e.api.pushReports())
	}
}

// A PR preview's new commit replaces the code in place: same namespace,
// no delete, the data kept, the services restarted with the new version.
func TestPRCommitChange(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	rt.ready = true
	ctx := testCtx(t)
	pt := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(goodYAML))
	pt.Kind, pt.Ref = runnerapi.KindPR, "pull/34"
	pt.Agent = &runnerapi.AgentTask{Provider: "claude"} // ignored for a PR preview
	feed(t, r, ctx, pt)
	eventually(t, "ready", func() bool { return api.last().State == runnerapi.StateReady })
	rt.mu.Lock()
	first := rt.last[runtime.Namespace(inst, taskID)]
	rt.mu.Unlock()
	if first.CodeVersion != commit || slices.ContainsFunc(first.Services, func(s runtime.Service) bool { return s.Name == agentService }) {
		t.Fatalf("first spec %+v", first)
	}

	next := "89abcdef0123456789abcdef0123456789abcdef"
	pt.Commit, pt.Generation, pt.State = next, 2, runnerapi.StateReady
	feed(t, r, ctx, pt)
	eventually(t, "ready again", func() bool {
		c := api.changes()
		return len(c) > 0 && c[len(c)-1].State == runnerapi.StateReady && slices.Contains(api.states(), runnerapi.StatePreparing)
	})
	rt.mu.Lock()
	second := rt.last[first.Namespace]
	deletes := len(rt.deletes)
	rt.mu.Unlock()
	api.mu.Lock()
	gets := api.codeGets
	api.mu.Unlock()
	if second.Namespace != first.Namespace || second.CodeVersion != next || deletes != 0 || gets != 2 {
		t.Fatalf("second spec %+v, deletes %d, code downloads %d", second, deletes, gets)
	}
}

func TestForkGetsNoSecrets(t *testing.T) {
	r, api, _, _, _ := dataRunner(t, withPrepare)
	ctx := testCtx(t)
	pt := pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(goodYAML))
	pt.Kind, pt.Fork = runnerapi.KindPR, true
	poll(r, ctx, pt)
	eventually(t, "the fork event", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		for _, rep := range api.reports {
			for _, ev := range rep.Events {
				if ev.Message == "Fork PR: project secrets are not given to it." && ev.Level == "info" {
					return true
				}
			}
		}
		return false
	})
	api.mu.Lock()
	calls := api.secretCalls
	api.mu.Unlock()
	if calls != 0 {
		t.Fatalf("%d secrets calls for a fork", calls)
	}
	r.mu.Lock()
	g := r.states[taskID].gen
	r.mu.Unlock()
	if g == nil || g.secrets == nil || g.secrets["KIT"] != "" {
		t.Fatalf("fork secrets %+v", g)
	}
}

func TestParseWork(t *testing.T) {
	out := []byte(workHead + "\n" + "2\t0\tb\x00bad\x00-\t-\ta\x001\t1\tb\x005\t0\tc-cut")
	rep, err := parseWork(out, true)
	if err != nil {
		t.Fatal(err)
	}
	want := []runnerapi.FileChange{{Path: "a", Binary: true}, {Path: "b", Added: 2}}
	if rep.Head != workHead || !rep.Truncated || !slices.Equal(rep.Changes, want) || !runnerapi.ValidWorkReport(rep) {
		t.Fatalf("report %+v", rep)
	}
	if rep, err := parseWork([]byte(workHead+"\n"), false); err != nil || rep.Changes == nil || len(rep.Changes) != 0 || rep.Truncated {
		t.Fatalf("no changes: %+v %v", rep, err)
	}
	if _, err := parseWork([]byte("fatal: not a git repository\n"), false); err == nil {
		t.Fatal("no HEAD taken")
	}
}

func TestPushDetail(t *testing.T) {
	long := strings.Repeat("é", 1500) + "the end"
	d := pushDetail(long)
	if len(d) > maxDetail || !strings.HasSuffix(d, "the end") || !strings.HasPrefix(d, "…") || !utf8Valid(d) {
		t.Fatalf("detail of %d bytes: %q", len(d), d[:10])
	}
	if pushDetail("short") != "short" {
		t.Fatal("short detail changed")
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "") == s }

func TestCheckToken(t *testing.T) {
	ok := runnerapi.PushToken{Token: "ghs_x", Remote: "https://github.com/o/r.git"}
	if err := checkToken(ok); err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]runnerapi.PushToken{
		"empty":       {Remote: ok.Remote},
		"quote":       {Token: `a"b`, Remote: ok.Remote},
		"no remote":   {Token: "x"},
		"http":        {Token: "x", Remote: "http://github.com/o/r.git"},
		"user in url": {Token: "x", Remote: "https://u:p@github.com/o/r.git"},
		"file revoke": {Token: "x", Remote: ok.Remote, RevokeURL: "file:///etc/passwd"},
	} {
		if checkToken(tok) == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
