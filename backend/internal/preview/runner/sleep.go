package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Milestone 6 (openspec/changes/m6/contracts.md §3.4): a ready preview
// without a visit for its idle time sleeps (its code services scaled to
// zero, data and volume kept); a page load, a queued message, a push or a
// backend-route request wakes it.

// nsOf is the namespace that holds the task: the stored one, a waiting
// workspace it took and the poll does not carry yet, or its own. mu held.
func (r *Runner) nsOf(t task) string {
	if t.Namespace != "" {
		return t.Namespace
	}
	if ts := r.states[t.ID]; ts != nil && ts.ns != "" {
		return ts.ns
	}
	return runtime.Namespace(r.instance, t.ID)
}

// listenWake lets the proxy's wake requests and the backend route kick
// tasks with ctx.
func (r *Runner) listenWake(ctx context.Context) {
	r.mu.Lock()
	r.runCtx = ctx
	r.mu.Unlock()
	r.opt.Routes.SetWake(r.wakeHost)
}

// wakeCtx is the context wakes kick tasks with; an ended one before Run.
func (r *Runner) wakeCtx() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runCtx == nil {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	return r.runCtx
}

// wakeHost is the proxy's wake hook: it marks the task with that preview
// host to wake and kicks it. It never blocks on the task's worker.
func (r *Runner) wakeHost(host string) {
	r.mu.Lock()
	id := ""
	for tid, t := range r.latest {
		if ts := r.states[tid]; ts != nil && t.PreviewHost == host && ts.shown == runnerapi.StateAsleep {
			ts.wakeReq, id = true, tid
		}
	}
	r.mu.Unlock()
	if id != "" {
		r.kick(r.wakeCtx(), id)
	}
}

// wakeWanted reports whether an asleep task must wake: a visit asked, or
// the poll brings a queued message or a push for it.
func (r *Runner) wakeWanted(t task, ts *taskState) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ts.wakeReq || r.messageWaiting(t) || (t.Push != nil && t.Push.ID > ts.pushEnded)
}

// messageWaiting reports a queued or running message this runner has not
// finished, or a turn that runs. mu held.
func (r *Runner) messageWaiting(t task) bool {
	if t.Agent == nil {
		return false
	}
	a := r.agents[t.ID]
	if a != nil && a.run != nil {
		return true
	}
	for _, m := range t.Agent.Messages {
		if (m.Status == runnerapi.MessageQueued || m.Status == runnerapi.MessageRunning) && (a == nil || !a.ended[m.ID]) {
			return true
		}
	}
	return false
}

// idleTime is the task's Settings.IdleMinutes; 0 (a task stored before
// milestone 6) is the default.
func idleTime(t task) time.Duration {
	m := t.Settings.IdleMinutes
	if m <= 0 {
		m = runnerapi.DefaultIdleMinutes
	}
	return time.Duration(m) * time.Minute
}

// maybeSleep puts a ready task to sleep after its idle time without a
// visit, unless a message, a push or a Job runs. The next pass (kicked
// here) applies it.
func (r *Runner) maybeSleep(ctx context.Context, t task, ts *taskState) {
	if ts.state != runnerapi.StateReady || ts.detail != "" {
		return // the disk check failed it, or it is not plain ready
	}
	now := time.Now()
	if ts.idleFrom.IsZero() {
		ts.idleFrom = now // ready before this runner started: the clock starts now
	}
	since := ts.idleFrom
	if v := r.opt.Routes.LastVisit(t.PreviewHost); v.After(since) {
		since = v
	}
	if now.Sub(since) < idleTime(t) || len(ts.jobs) > 0 || ts.push != nil || ts.refresh != nil ||
		(t.Push != nil && t.Push.ID > ts.pushEnded) {
		return
	}
	r.mu.Lock()
	busy := r.messageWaiting(t) || ts.wakeReq
	r.mu.Unlock()
	if busy {
		return
	}
	ts.asleep, ts.idleFrom = true, time.Time{}
	ts.sleepWhy = fmt.Sprintf("Asleep after %d minutes without a visit", int(idleTime(t)/time.Minute))

	r.kick(ctx, t.ID) // this worker runs again and applies it
}

// readyEvent is the timeline line of reaching ready: how long it took and
// the path it took (spec §15's speed goals are measured from it).
func (r *Runner) readyEvent(ts *taskState) string {
	switch {
	case ts.state == runnerapi.StateAsleep:
		return fmt.Sprintf("Awake again in %d s", int(time.Since(ts.startedAt).Round(time.Second)/time.Second))
	case ts.begunAt.IsZero():
		return "Preview is ready"
	}
	how := "new workspace"
	r.mu.Lock()
	if ts.pooled {
		how = "waiting workspace"
	}
	r.mu.Unlock()
	if ts.gen != nil && ts.gen.image != "" {
		how += "; project image " + ts.gen.image
	}
	return fmt.Sprintf("Ready in %d s (%s)", int(time.Since(ts.begunAt).Round(time.Second)/time.Second), how)
}
