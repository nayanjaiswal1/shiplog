package runner

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Milestone 3 (contract §6.1, §6.3): the data plan of each generation, the
// project's shared backend and UI-only tasks.

// taskPlan is what plan.Data and plan.Split decided for one generation.
type taskPlan struct {
	gen     int64
	choices []runnerapi.Choice
	run     map[string]bool // config services this task runs
	// backend are, for a UI-only task, the services it reaches on the
	// shared backend through the runner.
	backend []string
}

// mode is the plan's mode for a data service; "" when it has none.
func (p *taskPlan) mode(service string) string {
	for _, c := range p.choices {
		if c.Service == service {
			return c.Mode
		}
	}
	return ""
}

// isUI reports whether the task is a user's UI-only task.
func isUI(t task) bool { return t.Kind == runnerapi.KindTask && t.Settings.Type == runnerapi.TypeUI }

// servers are this runner's shared data servers as the last checks found
// them, for plan.Data and the poll.
func (r *Runner) servers() runnerapi.Servers {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := runnerapi.Servers{PostgresExtensions: []string{}, MinIO: r.minioOK}
	if r.opt.Postgres != nil && r.pgMajor > 0 {
		s.PostgresMajor, s.PostgresExtensions = r.pgMajor, slices.Clone(r.pgExts)
	}
	return s
}

// plan makes the generation's plan once and reports its choices; false
// when this pass ends (the task failed or the report must be retried).
func (r *Runner) plan(ctx context.Context, t task, ts *taskState, cfg *config.Config) bool {
	if ts.plan != nil && ts.plan.gen == t.Generation {
		return true
	}
	s := t.Settings
	p := &taskPlan{gen: t.Generation, run: map[string]bool{}}
	var ui, backend []string
	var err error
	switch {
	case t.Kind == runnerapi.KindBackend:
		s.Type = runnerapi.TypeFull // its own data; it runs the backend services only
		_, backend, err = plan.Split(cfg)
		for _, n := range backend {
			p.run[n] = true
		}
	case isUI(t):
		ui, p.backend, err = plan.Split(cfg)
		for _, n := range ui {
			p.run[n] = true
		}
	default:
		for _, sv := range cfg.Services {
			p.run[sv.Name] = true
		}
	}
	if err == nil {
		p.choices, err = plan.Data(cfg, s, r.servers())
	}
	var fe *plan.FieldError
	switch {
	case errors.As(err, &fe):
		r.fail(ctx, t, ts, fe.Message)
		return false
	case err != nil:
		r.fail(ctx, t, ts, err.Error())
		return false
	}
	if p.choices == nil {
		p.choices = []runnerapi.Choice{}
	}
	if len(p.choices) > runnerapi.MaxChoices {
		p.choices = p.choices[:runnerapi.MaxChoices]
	}
	if r.stale(t) {
		return false
	}
	err = r.opt.API.Report(ctx, t.ID, runnerapi.StateReport{State: ts.state, Detail: ts.detail, Choices: p.choices})
	if err != nil {
		r.passing(ctx, t, ts, fmt.Errorf("report the data plan: %w", err))
		return false
	}
	ts.plan = p
	ports := map[string]int{}
	if t.Kind == runnerapi.KindBackend {
		for _, sv := range cfg.Services {
			if p.run[sv.Name] && sv.Port > 0 {
				ports[sv.Name] = sv.Port
			}
		}
	}
	r.mu.Lock()
	// A new generation (a grown task is full stack now) starts unpaused.
	ts.cfg, ts.ports, ts.paused, ts.grew = cfg, ports, false, false
	r.mu.Unlock()
	return true
}

// waitBackend holds a UI-only task in starting until its shared backend is
// ready; false while it waits (a recheck is set).
func (r *Runner) waitBackend(ctx context.Context, t task, ts *taskState) bool {
	if !isUI(t) || live(ts.state) {
		return true
	}
	r.mu.Lock()
	b, listed := r.latest[t.BackendID]
	bs := r.states[t.BackendID]
	ready := listed && bs != nil && bs.shown == runnerapi.StateReady
	// Nothing else wakes an asleep backend for a UI task that has not
	// started: its services, the only ones that would call the backend
	// route, wait here.
	wake := listed && bs != nil && bs.shown == runnerapi.StateAsleep
	if wake {
		bs.wakeReq = true
	}
	r.mu.Unlock()
	if ready {
		return true
	}
	if wake {
		r.kick(ctx, t.BackendID)
	}
	what := "the shared backend"
	if listed {
		what = fmt.Sprintf("the shared backend (#%d)", b.Number)
	}
	if !r.reportStep(ctx, t, ts, "Waiting for "+what, "") {
		r.after(ctx, r.startRecheck, t.ID, ts)
	}
	return false
}

// backendURL is how a UI-only task's services reach a service of its
// shared backend: the runner's backend route (§4.5).
func (r *Runner) backendURL(t task, service string) string {
	return r.opt.CodeBase + "/backend/" + t.ID + "/" + runnerapi.Derive(t.key, "backend") + "/" + service
}

// repoPath turns a file_changed path into a repo path: inside /code only.
func repoPath(p string) (string, bool) {
	if strings.HasPrefix(p, "/") {
		rest, ok := strings.CutPrefix(p, "/code/")
		if !ok {
			return "", false
		}
		p = rest
	}
	p = path.Clean(p)
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

// fileChanged is called for each file_changed event of a turn. A UI-only
// task whose agent changed a file outside types.ui stops reaching the
// shared backend at once and asks the API, once, to make it full stack.
//
// ponytail: growth is seen from file_changed events only; a file a shell
// command changes is not. The shared backend never runs it (its own
// namespace and code). Upgrade: compare the code volume with the archive
// at the end of each turn.
func (r *Runner) fileChanged(ctx context.Context, taskID, changed string) {
	p, inside := repoPath(changed)
	if !inside {
		return
	}
	r.mu.Lock()
	t, ok := r.latest[taskID]
	ts := r.states[taskID]
	if !ok || ts == nil || !isUI(t) || ts.cfg == nil || ts.grew || plan.InUI(ts.cfg, p) {
		r.mu.Unlock()
		return
	}
	ts.paused, ts.grew = true, true
	r.wg.Add(1)
	r.mu.Unlock()
	r.log.Info("a UI-only task changed a file outside types.ui; making it full stack", "task", taskID, "path", p)
	go func() {
		defer r.wg.Done()
		req := runnerapi.GrowRequest{Path: string([]rune(p)[:min(len([]rune(p)), 1000)])}
		for wait := time.Second; ; wait = min(wait*2, 30*time.Second) {
			err := r.opt.API.Grow(ctx, taskID, req)
			var se *StatusError
			switch {
			case err == nil:
				return
			case errors.As(err, &se) && se.Permanent():
				r.log.Warn("the API refused to make the task full stack", "task", taskID, "error", err)
				return
			case ctx.Err() != nil:
				return
			}
			r.log.Warn("ask to make the task full stack", "task", taskID, "error", err, "retry_in", wait.String())
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}
