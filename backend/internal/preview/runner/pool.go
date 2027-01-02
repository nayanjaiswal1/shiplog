package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Milestone 6 (contracts §3.7): waiting workspaces. For each pool target
// the runner keeps SHIPLOG_POOL_SIZE namespaces with the code of the base
// branch's head (and the project image) unpacked and the agent pod up. A
// new agent task of that project on the base branch takes one instead of
// starting from nothing. A workspace holds no secret, key, login, data or
// task value: its Spec has the agent service only, with the gateway
// addresses.

const headEvery = 5 * time.Minute // a base branch's head is learnt at most this often

var branchRe = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]{0,199}$`)

// workspace is one waiting workspace; under Runner.mu. id keys its code
// archive and routes like a task id; it is never sent anywhere.
type workspace struct {
	ns, id, project, repo, commit string
	key                           []byte
	diskMiB                       int
	ready                         bool
	made                          time.Time
}

// head is a base branch's head and when it was learnt.
type head struct {
	commit string
	at     time.Time
}

// poolSoon runs a pool pass in the background unless one runs.
func (r *Runner) poolSoon(ctx context.Context) {
	r.mu.Lock()
	if r.opt.PoolSize <= 0 || r.repos == nil || r.rt == nil || r.poolBusy {
		r.mu.Unlock()
		return
	}
	r.poolBusy = true
	r.mu.Unlock()
	go func() {
		defer func() {
			r.mu.Lock()
			r.poolBusy = false
			r.mu.Unlock()
		}()
		r.poolPass(ctx)
	}()
}

// poolPass deletes workspaces of a left target or an old head, notes the
// ready ones and makes what is missing within the memory and count caps.
func (r *Runner) poolPass(ctx context.Context) {
	r.mu.Lock()
	rt, inst := r.rt, r.instance
	targets := slices.Clone(r.targets)
	all := make([]*workspace, 0, len(r.pool))
	for _, w := range r.pool {
		all = append(all, w)
	}
	r.mu.Unlock()

	want := map[string]runnerapi.PoolTarget{}
	for _, tg := range targets {
		if checkTarget(tg) == nil {
			if _, ok := want[tg.Project]; !ok {
				want[tg.Project] = tg
			}
		}
	}
	heads := map[string]string{}
	for p, tg := range want {
		if c, err := r.baseHead(ctx, tg); err == nil {
			heads[p] = c
		} else if ctx.Err() == nil {
			r.log.Warn("pool: learn the base head", "project", p, "error", err)
		}
	}
	for _, w := range all {
		tg, ok := want[w.project]
		h, known := heads[w.project]
		if !ok || tg.Repo != w.repo || (known && h != w.commit) {
			r.dropWorkspace(ctx, rt, w.ns)
			continue
		}
		if !w.ready {
			st, err := rt.Status(ctx, w.ns)
			if err == nil && st.Ready[agentService] {
				r.mu.Lock()
				w.ready = true
				r.mu.Unlock()
			}
		}
	}
	for _, tg := range targets {
		tg, ok := want[tg.Project]
		h, known := heads[tg.Project]
		if !ok || !known {
			continue
		}
		delete(want, tg.Project) // once per project
		for r.poolRoom(tg.Project) {
			if err := r.makeWorkspace(ctx, rt, inst, tg, h); err != nil {
				if ctx.Err() == nil {
					r.log.Info("pool: no waiting workspace", "project", tg.Project, "reason", err)
				}
				break
			}
		}
	}
}

func checkTarget(tg runnerapi.PoolTarget) error {
	_, name, _ := strings.Cut(tg.Repo, "/")
	if !validID(tg.Project) || !repoRe.MatchString(tg.Repo) || name == "." || name == ".." ||
		!branchRe.MatchString(tg.BaseBranch) || strings.Contains(tg.BaseBranch, "..") || strings.HasSuffix(tg.BaseBranch, "/") {
		return fmt.Errorf("bad pool target %q %q %q", tg.Project, tg.Repo, tg.BaseBranch)
	}
	return nil
}

// baseHead is the target's base branch head, learnt with a fetch into the
// bare cache at most every headEvery.
func (r *Runner) baseHead(ctx context.Context, tg runnerapi.PoolTarget) (string, error) {
	r.mu.Lock()
	h, ok := r.heads[tg.Project]
	r.mu.Unlock()
	if ok && time.Since(h.at) < headEvery {
		return h.commit, nil
	}
	c, _, err := r.cloneFetch(ctx, tg.Project, tg.Repo, "refs/heads/"+tg.BaseBranch)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.heads[tg.Project] = head{commit: c, at: time.Now()}
	r.mu.Unlock()
	return c, nil
}

// poolRoom reports whether one more workspace of project fits: the per
// target and total caps, and memory. mu not held.
func (r *Runner) poolRoom(project string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, w := range r.pool {
		if w.project == project {
			n++
		}
	}
	return n < r.opt.PoolSize && len(r.pool) < r.opt.PoolMax && r.memoryUsed()+r.opt.AgentMemoryMiB <= r.memoryCap()
}

// memoryCap is MaxMemoryMiB, or no cap. mu held.
func (r *Runner) memoryCap() int {
	if r.opt.MaxMemoryMiB <= 0 {
		return int(^uint(0) >> 1)
	}
	return r.opt.MaxMemoryMiB
}

// memoryUsed is the memory of the runner's running tasks and its waiting
// workspaces (an agent pod each). mu held.
func (r *Runner) memoryUsed() int {
	used := len(r.pool) * r.opt.AgentMemoryMiB
	for _, t := range r.latest {
		if t.Desired == runnerapi.DesiredRunning {
			used += t.Settings.MemoryMiB
		}
	}
	return used
}

// makeWorkspace fills a new waiting workspace at commit: the code from the
// bare cache, an approved preview.yml and, when it has prepare, the
// project image built by an earlier task (a pool never runs prepare).
func (r *Runner) makeWorkspace(ctx context.Context, rt runtime.Runtime, inst string, tg runnerapi.PoolTarget, commit string) error {
	id := uuid.NewString()
	w := &workspace{ns: runtime.PoolNamespace(inst), id: id, project: tg.Project, repo: tg.Repo, commit: commit,
		key: []byte(runnerapi.Derive(r.poolKey, "pool:"+id)), diskMiB: tg.Settings.DiskMiB, made: time.Now()}
	ok := false
	defer func() {
		if !ok {
			r.mu.Lock()
			delete(r.prepared, id)
			r.mu.Unlock()
			_ = r.cache.removeCode(id)
		}
	}()
	pt := task{Task: runnerapi.Task{ID: id, Project: tg.Project, Repo: tg.Repo, Ref: tg.BaseBranch, BaseBranch: tg.BaseBranch,
		Commit: commit, Kind: runnerapi.KindTask, Settings: tg.Settings}}
	path, err := r.cache.fetch(ctx, id, func(ctx context.Context, _ string) (io.ReadCloser, error) {
		rc, why := r.cachedCode(ctx, pt)
		if rc == nil {
			return nil, fmt.Errorf("the repo cache cannot serve it: %s", why)
		}
		return rc, nil
	})
	if err != nil {
		return err
	}
	body, err := readConfigFile(path)
	if err != nil || !utf8.Valid(body) {
		return fmt.Errorf("no usable %s: %v", "preview.yml", err)
	}
	sum := sha256.Sum256(body)
	if !slices.Contains(tg.ApprovedConfigs, hex.EncodeToString(sum[:])) {
		return fmt.Errorf("the preview.yml at %s is not approved", commit[:12])
	}
	cfg, err := r.parse(body)
	if err == nil {
		err = reserved(cfg)
	}
	if err != nil {
		return err
	}
	spec := runtime.Spec{
		Instance: inst, Pool: tg.Project, Namespace: w.ns, CodeVersion: commit,
		CodeURL:  r.opt.CodeBase + "/code/" + id + "/" + runnerapi.Derive(w.key, "code"),
		Services: []runtime.Service{r.agentSvc()},
		Limits:   runtime.Limits{MemoryMiB: tg.Settings.MemoryMiB, CPUMilli: r.opt.TaskCPUMilli, Pods: taskPods, DiskMiB: tg.Settings.DiskMiB},
	}
	if cfg.Prepare != nil {
		k, err := r.keys(pt, cfg, r.image(cfg), false)
		if err != nil {
			return err
		}
		p := r.cache.preparedPath(id, k.prepare, true)
		if !r.assign(id, p) {
			return fmt.Errorf("no project image yet for %s", k.prepare[:12])
		}
		spec.PreparedURL = r.opt.CodeBase + "/prepared/" + id + "/" + runnerapi.Derive(w.key, "prepared")
	}
	r.mu.Lock()
	if len(r.pool) >= r.opt.PoolMax || r.memoryUsed()+r.opt.AgentMemoryMiB > r.memoryCap() {
		r.mu.Unlock()
		return fmt.Errorf("no room left")
	}
	r.pool[w.ns] = w // held before it exists, so repair leaves it
	r.mu.Unlock()
	if err := rt.Ensure(ctx, spec); err != nil {
		r.dropWorkspace(ctx, rt, w.ns)
		return fmt.Errorf("create it: %w", err)
	}
	ok = true
	r.log.Info("pool: made a waiting workspace", "project", tg.Project, "namespace", w.ns, "commit", commit[:12])
	return nil
}

// dropWorkspace deletes a waiting workspace that is still in the pool.
func (r *Runner) dropWorkspace(ctx context.Context, rt runtime.Runtime, ns string) {
	r.mu.Lock()
	w := r.pool[ns]
	delete(r.pool, ns)
	if w != nil {
		delete(r.prepared, w.id)
	}
	r.mu.Unlock()
	if w == nil {
		return
	}
	if err := r.cache.removeCode(w.id); err != nil {
		r.log.Warn("pool: remove the code", "error", err)
	}
	if _, err := rt.Delete(ctx, ns); err != nil && ctx.Err() == nil {
		// Repair deletes it: it is no longer held.
		r.log.Warn("pool: delete a waiting workspace", "namespace", ns, "error", err)
	}
}

// evictPool deletes waiting workspaces, oldest first, while the runner's
// tasks and pool pass its memory cap (the task t is already counted).
func (r *Runner) evictPool(ctx context.Context, rt runtime.Runtime) {
	r.mu.Lock()
	var out []string
	for used, limit := r.memoryUsed(), r.memoryCap(); used > limit && len(r.pool) > len(out); used -= r.opt.AgentMemoryMiB {
		var old *workspace
		for _, w := range r.pool {
			if !slices.Contains(out, w.ns) && (old == nil || w.made.Before(old.made)) {
				old = w
			}
		}
		out = append(out, old.ns)
	}
	r.mu.Unlock()
	for _, ns := range out {
		r.log.Info("pool: deleted a waiting workspace for memory", "namespace", ns)
		r.dropWorkspace(ctx, rt, ns)
	}
}

// take gives a newly claimed agent task of a pool target a ready waiting
// workspace of its project: preparing with the namespace is reported and
// the namespace recorded before anything touches it. It returns the
// namespace and true when taken. An error means the report failed: the
// API may have stored the namespace even so, so the workspace never goes
// back to the pool; the caller retries and the same report is sent again
// (the API accepts the same namespace again before starting).
func (r *Runner) take(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, inst string) (string, bool, error) {
	w := ts.taking
	if w == nil {
		if r.opt.PoolSize <= 0 || t.Kind != runnerapi.KindTask || t.Agent == nil || t.Fork || t.Namespace != "" ||
			t.Ref != t.BaseBranch || ts.ensuredGen != 0 {
			return "", false, nil
		}
		if _, ok := r.ledger.get(t.ID, runnerapi.ResourceNamespace, runtime.Namespace(inst, t.ID)); ok {
			return "", false, nil // its own namespace may exist
		}
		r.mu.Lock()
		for _, c := range r.pool {
			if c.ready && c.project == t.Project && c.repo == t.Repo && c.diskMiB == t.Settings.DiskMiB && (w == nil || c.made.Before(w.made)) {
				w = c
			}
		}
		if w != nil {
			delete(r.pool, w.ns)
			ts.ns, ts.pooled = w.ns, true // held from here on: repair leaves it
		}
		r.mu.Unlock()
		if w == nil {
			return "", false, nil
		}
		ts.taking = w
	}
	err := r.opt.API.Report(ctx, t.ID, runnerapi.StateReport{State: runnerapi.StatePreparing, Namespace: w.ns,
		Events: []runnerapi.Event{{At: time.Now().UTC(), Level: "info", Message: "Took a waiting workspace at " + w.commit[:12]}}})
	if err != nil {
		r.log.Warn("pool: report the taken workspace", "task", t.ID, "error", err)
		return "", false, fmt.Errorf("report the taken workspace: %w", err)
	}
	ts.taking = nil
	if err := r.record(t, runnerapi.ResourceNamespace, w.ns, false, runnerapi.ResourceCreated); err != nil {
		// The API stored the namespace: the task keeps it either way, and
		// the next Ensure records it again.
		r.log.Warn("pool: record the taken workspace", "task", t.ID, "error", err)
	}
	ts.state, ts.detail = runnerapi.StatePreparing, ""
	r.mu.Lock()
	ts.shown = runnerapi.StatePreparing
	delete(r.prepared, w.id)
	r.mu.Unlock()
	if err := r.cache.removeCode(w.id); err != nil {
		r.log.Warn("pool: remove the code", "error", err)
	}
	r.log.Info("pool: a task took a waiting workspace", "task", t.ID, "namespace", w.ns)
	r.poolSoon(ctx) // its replacement
	return w.ns, true, nil
}

// poolKeyOf is the route key of a waiting workspace's id. mu held.
func (r *Runner) poolKeyOf(id string) ([]byte, bool) {
	for _, w := range r.pool {
		if w.id == id {
			return w.key, true
		}
	}
	return nil, false
}

// poolHeld reports whether a namespace is a waiting workspace or a task's
// (taken) namespace. mu held.
func (r *Runner) poolHeld(ns string) bool {
	if _, ok := r.pool[ns]; ok {
		return true
	}
	for id, t := range r.latest {
		if t.Namespace == ns {
			return true
		}
		if ts := r.states[id]; ts != nil && ts.ns == ns {
			return true
		}
	}
	return false
}

// cacheReport is CacheReport for the poll. mu held.
func (r *Runner) cacheReport() runnerapi.CacheReport {
	pool := []runnerapi.PoolWorkspace{}
	for _, w := range r.pool {
		pool = append(pool, runnerapi.PoolWorkspace{Project: w.project, Commit: w.commit, Ready: w.ready})
	}
	return runnerapi.CacheReport{Images: r.images(), Pool: pool[:min(len(pool), runnerapi.MaxCacheItems)]}
}

// removeFile drops a file that may be missing.
func removeFile(p string) error {
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
