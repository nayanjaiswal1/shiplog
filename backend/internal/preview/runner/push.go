package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Milestone 5: the agent workspace's git history, work reports and pushes
// (openspec/changes/m5/contracts.md §3.1, §3.2).
const (
	gitTimeout    = 2 * time.Minute
	bundleTimeout = 10 * time.Minute
	pushTimeout   = 600 // seconds the push Job may run
	maxWorkOutput = 4 << 20
)

// gitExec runs gitScript in the task's agent container. No token is ever
// among its arguments, input or environment.
func (r *Runner) gitExec(ctx context.Context, t task, d time.Duration, stdout, stderr io.Writer, args ...string) (int, error) {
	r.mu.Lock()
	rt, inst := r.rt, r.instance
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	code, err := rt.Exec(ctx, runtime.Namespace(inst, t.ID), agentService, runtime.Exec{
		Command: append([]string{"sh", "-c", gitScript, "shiplog-git", "/code"}, args...), Stdout: stdout, Stderr: stderr,
	})
	if err == nil && code != 0 {
		err = fmt.Errorf("git in the agent container: exit %d: %s", code, stderrText(stderr))
	}
	return code, err
}

func stderrText(w io.Writer) string {
	if s, ok := w.(fmt.Stringer); ok {
		return strings.TrimSpace(s.String())
	}
	return ""
}

// saveWork commits what the agent left and reports the workspace's HEAD
// and changed files (contracts §3.1.2). It returns HEAD.
func (r *Runner) saveWork(ctx context.Context, t task, ts *taskState, message string) (string, error) {
	out := &firstBytes{max: maxWorkOutput}
	if _, err := r.gitExec(ctx, t, gitTimeout, out, &tail{ts: ts}, "commit", t.Commit, message); err != nil {
		return "", fmt.Errorf("commit the work: %w", err)
	}
	rep, err := parseWork(out.buf.Bytes(), out.over)
	if err != nil {
		return "", err
	}
	if err := r.opt.API.Work(ctx, t.ID, rep); err != nil && ctx.Err() == nil {
		// The next turn or push sends it again.
		r.log.Warn("report the work", "task", t.ID, "error", err)
	}
	return rep.Head, nil
}

// firstBytes keeps the first max bytes written and drops the rest, so the
// writer never blocks.
type firstBytes struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (f *firstBytes) Write(p []byte) (int, error) {
	room := f.max - f.buf.Len()
	if len(p) > room {
		f.buf.Write(p[:max(room, 0)])
		f.over = true
		return len(p), nil
	}
	f.buf.Write(p)
	return len(p), nil
}

// parseWork reads gitScript's commit output: HEAD, a newline, then
// numstat -z records "added\tremoved\tpath\0". cut says the output was
// cut, so its last record may be partial.
func parseWork(out []byte, cut bool) (runnerapi.WorkReport, error) {
	head, rest, ok := bytes.Cut(out, []byte{'\n'})
	if !ok || !commitRe.Match(head) {
		return runnerapi.WorkReport{}, fmt.Errorf("commit the work: no HEAD in %q", firstLine(string(out)))
	}
	rep := runnerapi.WorkReport{Head: string(head), Changes: []runnerapi.FileChange{}, Truncated: cut}
	recs := bytes.Split(rest, []byte{0})
	if cut {
		recs = recs[:len(recs)-1]
	}
	for _, rec := range recs {
		if len(rec) == 0 {
			continue
		}
		f := strings.SplitN(string(rec), "\t", 3)
		if len(f) != 3 || f[2] == "" || len(f[2]) > 1000 || strings.HasPrefix(f[2], "/") || !utf8.ValidString(f[2]) {
			rep.Truncated = true // a path the API cannot store is left out
			continue
		}
		c := runnerapi.FileChange{Path: f[2]}
		if f[0] == "-" && f[1] == "-" {
			c.Binary = true
		} else {
			add, err1 := strconv.Atoi(f[0])
			del, err2 := strconv.Atoi(f[1])
			if err1 != nil || err2 != nil || add < 0 || del < 0 {
				rep.Truncated = true
				continue
			}
			c.Added, c.Removed = add, del
		}
		rep.Changes = append(rep.Changes, c)
	}
	slices.SortFunc(rep.Changes, func(a, b runnerapi.FileChange) int { return strings.Compare(a.Path, b.Path) })
	rep.Changes = slices.CompactFunc(rep.Changes, func(a, b runnerapi.FileChange) bool { return a.Path == b.Path })
	if len(rep.Changes) > runnerapi.MaxChanges {
		rep.Changes, rep.Truncated = rep.Changes[:runnerapi.MaxChanges], true
	}
	return rep, nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

// bundleRef is a push's bundle in the cache, served to its push Job only.
type bundleRef struct {
	push int64
	path string
}

func bundlePurpose(pushID int64) string { return "bundle-" + strconv.FormatInt(pushID, 10) }

// pushState is the task's push in progress. Only the task's worker uses it.
type pushState struct {
	id       int64
	running  bool   // the API knows it runs
	workHead string // HEAD the bundle was made from; set once bundled
	jobAdded bool
	tries    int // passing errors in a row
}

func pushJobName(id int64) string { return "push-" + strconv.FormatInt(id, 10) }

// push moves the task's push on by one step per pass (contracts §3.2,
// steps 2 to 6): report running, commit and bundle the work, fetch the
// token, run the push Job, report its outcome and clean up. A push Job
// runs beside the services; the pass never waits on it.
// ponytail: a push waits while its task is failed or its agent is not
// ready; fail the push instead if such pushes linger.
func (r *Runner) push(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, st runtime.Status, base runtime.Spec, agentReady bool) {
	if ts.push != nil && (t.Push == nil || t.Push.ID != ts.push.id || ts.push.id <= ts.pushEnded) {
		// Ended, replaced, or reported with its cleanup left: what is
		// left of it goes.
		if err := r.endPush(ctx, rt, t, ts, base); err != nil {
			r.log.Warn("clean up a push", "task", t.ID, "error", err)
			r.after(ctx, r.retryAfter, t.ID, ts)
			return
		}
	}
	if t.Push == nil || t.Push.ID <= ts.pushEnded {
		return
	}
	if ts.push == nil {
		// A running push after a restart runs again from step 2.
		ts.push = &pushState{id: t.Push.ID, running: t.Push.Status == runnerapi.PushRunning}
	}
	ps := ts.push
	name := pushJobName(ps.id)
	if !ps.jobAdded {
		if _, left := st.Jobs[name]; left {
			// From before a restart: its token is spent; it goes first.
			if err := r.ensureJobs(ctx, rt, t, ts, base); err != nil {
				r.pushTrouble(ctx, rt, t, ts, base, fmt.Errorf("remove an earlier push Job: %w", err))
				return
			}
			r.after(ctx, r.startRecheck, t.ID, ts)
			return
		}
	}

	// 2. Running.
	if !ps.running {
		if err := r.opt.API.Push(ctx, t.ID, ps.id, runnerapi.PushReport{Status: runnerapi.PushRunning}); err != nil {
			r.pushTrouble(ctx, rt, t, ts, base, err)
			return
		}
		ps.running = true
	}

	// 2-3. Leftovers, work report and the bundle, with no turn running.
	if ps.workHead == "" {
		if !agentReady {
			r.after(ctx, r.startRecheck, t.ID, ts)
			return
		}
		if !r.holdTurns(t.ID) {
			r.after(ctx, r.startRecheck, t.ID, ts) // the running turn ends first
			return
		}
		head, path, err := r.bundleWork(ctx, t, ts, ps.id)
		r.releaseTurns(ctx, t.ID)
		if err != nil {
			if errors.Is(err, errBundleTooBig) {
				r.endPushWith(ctx, rt, t, ts, base, runnerapi.PushError, err.Error())
				return
			}
			r.pushTrouble(ctx, rt, t, ts, base, err)
			return
		}
		r.mu.Lock()
		r.bundles[t.ID] = &bundleRef{push: ps.id, path: path}
		r.mu.Unlock()
		ps.workHead, ps.tries = head, 0
	}

	// 4-5. The token, then the Job.
	if !ps.jobAdded {
		tok, err := r.opt.API.PushToken(ctx, t.ID, ps.id)
		var se *StatusError
		switch {
		case errors.As(err, &se) && (se.Code == http.StatusConflict || se.Code == http.StatusNotFound):
			reason := runnerapi.PushError
			if se.Reason == "no_app" || se.Reason == "app_permissions" {
				reason = runnerapi.PushPermission
			}
			r.endPushWith(ctx, rt, t, ts, base, reason, se.Msg)
			return
		case err != nil:
			r.pushTrouble(ctx, rt, t, ts, base, err)
			return
		}
		ts.hide("push token", tok.Token)
		if err := checkToken(tok); err != nil {
			r.endPushWith(ctx, rt, t, ts, base, runnerapi.PushError, err.Error())
			return
		}
		ts.jobs = append(ts.jobs, r.pushJob(t, *t.Push, tok))
		ps.jobAdded, ps.tries = true, 0
		if err := r.ensureJobs(ctx, rt, t, ts, base); err != nil {
			r.pushTrouble(ctx, rt, t, ts, base, err)
			return
		}
		r.after(ctx, r.startRecheck, t.ID, ts)
		return
	}
	js, ok := st.Jobs[name]
	switch {
	case !ok:
		// Not seen yet, or removed behind our back: apply again.
		if err := r.ensureJobs(ctx, rt, t, ts, base); err != nil {
			r.pushTrouble(ctx, rt, t, ts, base, err)
			return
		}
		r.after(ctx, r.startRecheck, t.ID, ts)
		return
	case !js.Done && !js.Failed:
		r.after(ctx, r.startRecheck, t.ID, ts)
		return
	}

	// 6. The outcome.
	rep := pushOutcome(js)
	if rep.Status == runnerapi.PushFailed {
		rep.Detail = pushDetail(ts.redact(rep.Detail))
	}
	r.reportPush(ctx, rt, t, ts, base, rep)
}

// pushJob is the clean throwaway Job of the push: the tool image, no code,
// the token only in its Secret.
func (r *Runner) pushJob(t task, p runnerapi.PushRequest, tok runnerapi.PushToken) runtime.Job {
	user := tok.Username
	if user == "" {
		user = "x-access-token"
	}
	return runtime.Job{
		Name: pushJobName(p.ID), Image: r.opt.DefaultImage, Run: pushScript, NoCode: true,
		Env: map[string]string{
			"BUNDLE_URL":  r.opt.CodeBase + "/bundle/" + t.ID + "/" + runnerapi.Derive(t.key, bundlePurpose(p.ID)),
			"REMOTE":      tok.Remote,
			"BRANCH":      p.Branch,
			"BASE_COMMIT": p.BaseCommit,
			"NEW_BRANCH":  newBranchEnv(p.NewBranch),
			"PUSH_USER":   user,
			"REVOKE_URL":  tok.RevokeURL,
		},
		SecretEnv: map[string]string{"PUSH_TOKEN": tok.Token},
		MemoryMiB: runtime.NoCodeMemoryMiB, TimeoutSecs: pushTimeout,
	}
}

func newBranchEnv(b bool) string {
	if b {
		return "1"
	}
	return ""
}

// checkToken checks the API's push token before it goes anywhere.
func checkToken(tok runnerapi.PushToken) error {
	if tok.Token == "" || strings.ContainsAny(tok.Token, " \t\r\n\"\\") || strings.ContainsAny(tok.Username, ":\r\n\"\\") {
		return errors.New("the API sent an unusable push token")
	}
	for i, u := range []string{tok.Remote, tok.RevokeURL} {
		if i == 1 && u == "" {
			continue // no revoke URL: the token expires by itself
		}
		p, err := url.Parse(u)
		if err != nil || p.Scheme != "https" || p.Host == "" || p.User != nil || strings.ContainsAny(u, " \t\r\n\"") {
			return fmt.Errorf("the API sent a push URL that is not plain https: %q", u)
		}
	}
	return nil
}

// bundleWork commits the leftovers, reports the work and streams the
// bundle into the cache. It returns the work's HEAD and the bundle's path.
func (r *Runner) bundleWork(ctx context.Context, t task, ts *taskState, pushID int64) (string, string, error) {
	head, err := r.saveWork(ctx, t, ts, fmt.Sprintf("shiplog: work before push %d", pushID))
	if err != nil {
		return "", "", err
	}
	path, err := r.cache.storeBundle(t.ID, pushID, func(w io.Writer) error {
		_, err := r.gitExec(ctx, t, bundleTimeout, w, &tail{ts: ts}, "bundle", t.Commit)
		return err
	})
	if err != nil {
		return "", "", fmt.Errorf("bundle the work: %w", err)
	}
	return head, path, nil
}

// pushOutcome reads the push Job's end (contracts §5.5).
func pushOutcome(js runtime.JobStatus) runnerapi.PushReport {
	last := lastLine(js.Message)
	if js.Done {
		f := strings.Fields(last)
		if len(f) == 3 && f[0] == pushedPrefix && commitRe.MatchString(f[1]) && commitRe.MatchString(f[2]) {
			return runnerapi.PushReport{Status: runnerapi.PushDone, Head: f[1], WorkHead: f[2]}
		}
		return runnerapi.PushReport{Status: runnerapi.PushFailed, Reason: runnerapi.PushError,
			Detail: "The push Job ended without saying what it pushed: " + last}
	}
	rep := runnerapi.PushReport{Status: runnerapi.PushFailed, Reason: runnerapi.PushError, Detail: strings.TrimSpace(js.Message)}
	switch js.ExitCode {
	case pushExitRejected:
		rep.Reason, rep.Detail = runnerapi.PushRejected, last
	case pushExitEmpty:
		rep.Reason, rep.Detail = runnerapi.PushEmpty, last
	case pushExitWorkflow:
		rep.Reason, rep.Detail = runnerapi.PushWorkflow, last
	}
	if rep.Detail == "" {
		rep.Detail = "The push Job failed."
	}
	return rep
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

// pushDetail keeps a redacted detail within the API's 2000 bytes, on a
// rune boundary, keeping the end (where errors are).
func pushDetail(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	if len(s) <= maxDetail {
		return s
	}
	s = s[len(s)-(maxDetail-len("…")):]
	for !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return "…" + s
}

// pushTrouble counts a passing error; after maxFailures in a row the push
// fails with it.
func (r *Runner) pushTrouble(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec, err error) {
	if ctx.Err() != nil || r.stale(t) {
		return
	}
	var se *StatusError
	if errors.As(err, &se) && se.Permanent() {
		// The API refused the report: the push ended there.
		r.log.Warn("the API refused a push step; leaving the push", "task", t.ID, "push", ts.push.id, "error", err)
		ts.pushEnded = ts.push.id
		if err := r.endPush(ctx, rt, t, ts, base); err != nil {
			r.after(ctx, r.retryAfter, t.ID, ts)
		}
		return
	}
	ts.push.tries++
	r.log.Warn("push", "task", t.ID, "push", ts.push.id, "attempt", ts.push.tries, "error", err)
	if ts.push.tries >= maxFailures {
		r.endPushWith(ctx, rt, t, ts, base, runnerapi.PushError, err.Error())
		return
	}
	r.after(ctx, r.retryAfter, t.ID, ts)
}

// endPushWith reports the push failed with reason and ends it.
func (r *Runner) endPushWith(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec, reason, detail string) {
	r.reportPush(ctx, rt, t, ts, base, runnerapi.PushReport{Status: runnerapi.PushFailed, Reason: reason, Detail: pushDetail(ts.redact(detail))})
}

// reportPush sends the push's outcome, retried, then removes its Job,
// Secret and bundle.
func (r *Runner) reportPush(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec, rep runnerapi.PushReport) {
	if err := r.opt.API.Push(ctx, t.ID, ts.push.id, rep); err != nil {
		var se *StatusError
		if !errors.As(err, &se) || !se.Permanent() {
			if ctx.Err() == nil {
				r.log.Warn("report a push", "task", t.ID, "push", ts.push.id, "error", err)
				r.after(ctx, r.retryAfter, t.ID, ts)
			}
			return
		}
		r.log.Warn("the API refused a push report; leaving the push", "task", t.ID, "push", ts.push.id, "error", err)
	}
	r.log.Info("push ended", "task", t.ID, "push", ts.push.id, "status", rep.Status, "reason", rep.Reason)
	ts.pushEnded = ts.push.id
	if err := r.endPush(ctx, rt, t, ts, base); err != nil {
		r.log.Warn("clean up a push", "task", t.ID, "error", err)
		r.after(ctx, r.retryAfter, t.ID, ts)
	}
}

// endPush deletes the push's Job, its Secret and its bundle, and lets
// turns run again.
func (r *Runner) endPush(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, base runtime.Spec) error {
	name := pushJobName(ts.push.id)
	if slices.ContainsFunc(ts.jobs, func(j runtime.Job) bool { return j.Name == name }) {
		ts.jobs = slices.DeleteFunc(ts.jobs, func(j runtime.Job) bool { return j.Name == name })
		if err := r.ensureJobs(ctx, rt, t, ts, base); err != nil {
			return err
		}
	}
	r.mu.Lock()
	b := r.bundles[t.ID]
	delete(r.bundles, t.ID)
	r.mu.Unlock()
	if b != nil {
		if err := os.Remove(b.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			r.log.Warn("remove a push bundle", "task", t.ID, "error", err)
		}
	}
	r.releaseTurns(ctx, t.ID)
	ts.push = nil
	return nil
}

// holdTurns keeps new turns from starting while a push waits to commit
// and bundle the work; it reports whether no turn runs now.
func (r *Runner) holdTurns(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.agent(id)
	a.pushing = true
	return a.run == nil
}

// releaseTurns lets turns start again.
func (r *Runner) releaseTurns(ctx context.Context, id string) {
	r.mu.Lock()
	a := r.agents[id]
	held := a != nil && a.pushing
	if held {
		a.pushing = false
	}
	r.mu.Unlock()
	if held {
		r.maybeTurn(ctx, id)
	}
}
