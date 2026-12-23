// Package runner is shiplog-runner's control loop: it polls the API for the
// tasks assigned to this runner and makes the cluster match each one, one
// goroutine per task at a time. It never touches a task the API did not list.
package runner

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/nayanjaiswal1/kit/httputil"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/gateway"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/data"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/proxy"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const (
	concurrency    = 4                // tasks reconciled at once
	fullPass       = 60 * time.Second // every task again, even without a poll change
	repairEvery    = 5 * time.Minute
	startRecheck   = 5 * time.Second
	deleteRecheck  = 3 * time.Second
	retryAfter     = 15 * time.Second // after a passing error (API, cluster)
	maxFailures    = 5                // passing errors in a row before the task fails
	isolationLimit = 2 * time.Minute
	isolationRetry = time.Minute     // first re-check after a failed isolation check
	isolationMax   = 5 * time.Minute // longest wait between re-checks
	maxDetail      = 2000
	// Namespace limits not configurable in 1a.
	taskPods    = 20
	taskDiskMiB = 10 << 10 // ponytail: fixed 10 GiB per task; make it a setting when projects need more
	// preparedMaxIdle: shared prepared archives unused this long are deleted.
	// ponytail: the cache is not persistent, so a restart rebuilds them too.
	preparedMaxIdle = 7 * 24 * time.Hour
)

// Options configure a Runner.
type Options struct {
	API *Client
	// NewRuntime builds the runtime once the API has told the instance.
	NewRuntime    func(instance string) (runtime.Runtime, error)
	Routes        *proxy.Table
	Version       string
	PreviewURL    string // template with {host}
	MaxTasks      int
	TaskMemoryMiB int
	TaskCPUMilli  int
	DataDir       string
	// CodeCacheMiB bounds the code archives kept under DataDir; keep it below
	// the data volume's size.
	CodeCacheMiB int
	// CodeBase is how task pods reach the code server,
	// "http://<service>.<runner namespace>.svc:<port>".
	CodeBase string
	// DefaultImage runs services and Jobs of a config without an image.
	DefaultImage string
	// Postgres and MinIO are the shared data servers; nil when the runner
	// has none, and a config asking for one then fails.
	Postgres data.Postgres
	MinIO    data.MinIO
	Log      *slog.Logger
	// Coding agent (milestone 2). Agents are the CLIs by provider name;
	// Gateway swaps a turn's pass for the key; GatewayBase is how agent
	// containers reach it, "http://<service>.<runner namespace>.svc:<port>".
	Agents         map[string]coding.Agent
	Gateway        *gateway.Gateway
	GatewayBase    string
	AgentImage     string
	AgentMemoryMiB int
	TurnTimeout    time.Duration // 0 = DefaultTurnTimeout
}

// task is a validated poll entry.
type task struct {
	runnerapi.Task
	key []byte
}

// taskState is what the runner remembers about one task between passes.
// Only the task's own worker reads or writes it, except timerSet (under mu).
type taskState struct {
	state, detail string // last state known to the API
	doneGen       int64  // generation that ended in failed or needs_approval
	ensuredGen    int64
	startedAt     time.Time
	body          []byte // preview.yml at the commit, read once
	host          string // preview host with a route in the proxy
	failures      int
	timerSet      bool
	stopFetch     context.CancelFunc // ends a running code download (under mu)

	gen      *gen              // the 1b steps of the current generation
	services []runtime.Service // what a Job runs beside: the services the task runs
	jobs     []runtime.Job     // the Jobs in the task's Spec now
	jobGen   map[string]int64  // generation that added each Job in jobs
	hmu      sync.Mutex        // guards hidden: turns redact beside the worker
	hidden   map[string]string // secret value → name, replaced in every report
	dataGone bool              // the task's database and bucket are deleted
}

// hide makes reports show value as "[secret name]", also where it appears
// JSON-escaped (a tool's raw input, a re-encoded block), with and without
// HTML escaping.
func (ts *taskState) hide(name, value string) {
	if value == "" {
		return
	}
	ts.hmu.Lock()
	defer ts.hmu.Unlock()
	if ts.hidden == nil {
		ts.hidden = map[string]string{}
	}
	ts.hidden[value] = name
	for _, html := range []bool{true, false} {
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(html)
		_ = enc.Encode(value) // a string always encodes
		q := b.String()       // "value"\n
		ts.hidden[q[1:len(q)-2]] = name
	}
}

// longest is the length of the longest hidden value.
func (ts *taskState) longest() int {
	ts.hmu.Lock()
	defer ts.hmu.Unlock()
	n := 0
	for v := range ts.hidden {
		n = max(n, len(v))
	}
	return n
}

// redact replaces every known secret value of the task in s, longest first.
func (ts *taskState) redact(s string) string {
	ts.hmu.Lock()
	defer ts.hmu.Unlock()
	if len(ts.hidden) == 0 {
		return s
	}
	vals := make([]string, 0, len(ts.hidden))
	for v := range ts.hidden {
		vals = append(vals, v)
	}
	slices.SortFunc(vals, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, 2*len(vals))
	for _, v := range vals {
		pairs = append(pairs, v, "[secret "+ts.hidden[v]+"]")
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// Runner reconciles this runner's tasks.
type Runner struct {
	opt   Options
	log   *slog.Logger
	cache *cache
	sem   chan struct{}
	wg    sync.WaitGroup

	// Test hooks; production uses the constants above and config.Parse.
	startRecheck, deleteRecheck, retryAfter, isolationRetry time.Duration
	turnTimeout, reportEvery                                time.Duration
	parse                                                   func([]byte) (*config.Config, error)

	mu        sync.Mutex
	rt        runtime.Runtime
	instance  string
	latest    map[string]task
	states    map[string]*taskState
	running   map[string]bool
	dirty     map[string]bool
	isolation error // nil once CheckIsolation passed
	dataErr   error // nil once the shared data servers' checks passed
	pgMajor   int   // the shared Postgres' major version
	checked   bool  // CheckIsolation has run
	seen      int64 // largest generation in any poll answer
	polled    bool
	pollErr   string
	unknown   []string
	// unknownData are task data on the shared servers whose task the API
	// did not list: shown, never deleted.
	unknownData []string
	locks       map[string]string  // build lock → task id holding it
	uploads     map[string]*upload // task id → its running prepare's upload
	prepared    map[string]string  // task id → its prepared archive
	agents      map[string]*agentState
	gwKeys      map[string]bool // key ids given to the gateway
}

// New prepares a runner; Run starts it.
func New(opt Options) (*Runner, error) {
	c, err := newCache(opt.DataDir, int64(opt.CodeCacheMiB)<<20)
	if err != nil {
		return nil, err
	}
	if opt.Log == nil {
		opt.Log = slog.Default()
	}
	if opt.TurnTimeout == 0 {
		opt.TurnTimeout = DefaultTurnTimeout
	}
	return &Runner{
		opt: opt, log: opt.Log, cache: c, sem: make(chan struct{}, concurrency),
		startRecheck: startRecheck, deleteRecheck: deleteRecheck, retryAfter: retryAfter, isolationRetry: isolationRetry,
		turnTimeout: opt.TurnTimeout, reportEvery: reportEvery,
		parse:  config.Parse,
		latest: map[string]task{}, states: map[string]*taskState{},
		running: map[string]bool{}, dirty: map[string]bool{},
		locks: map[string]string{}, uploads: map[string]*upload{}, prepared: map[string]string{},
		agents: map[string]*agentState{}, gwKeys: map[string]bool{},
	}, nil
}

var instanceRe = regexp.MustCompile(`^[a-z0-9]{1,8}$`)

// Run polls until ctx ends, then waits for running work to stop.
func (r *Runner) Run(ctx context.Context) error {
	defer r.wg.Wait()
	// The first poll takes no tasks; it tells the instance the runtime needs.
	first, err := r.pollRetry(ctx, runnerapi.PollRequest{RunnerVersion: r.opt.Version, PreviewURL: r.opt.PreviewURL})
	if err != nil {
		return err
	}
	if !instanceRe.MatchString(first.Instance) {
		return fmt.Errorf("api sent a bad runner instance %q", first.Instance)
	}
	rt, err := r.opt.NewRuntime(first.Instance)
	if err != nil {
		return fmt.Errorf("runtime: %w", err)
	}
	iso := r.checkIsolation(ctx, rt)
	dataErr := r.checkData(ctx)
	if ctx.Err() != nil {
		return nil
	}
	r.mu.Lock()
	r.rt, r.instance, r.isolation, r.dataErr, r.checked = rt, first.Instance, iso, dataErr, true
	r.mu.Unlock()
	r.handle(ctx, first)

	r.wg.Add(2)
	go r.every(ctx, fullPass, false, r.kickAll)
	go r.every(ctx, repairEvery, true, r.repair)
	if iso != nil || dataErr != nil {
		r.wg.Add(1)
		go r.recheck(ctx, rt)
	}

	for ctx.Err() == nil {
		resp, err := r.pollRetry(ctx, runnerapi.PollRequest{
			RunnerVersion: r.opt.Version, PreviewURL: r.opt.PreviewURL,
			MaxTasks: r.maxTasks(), Since: r.since(),
		})
		if err != nil {
			break
		}
		if resp.Instance != first.Instance {
			return fmt.Errorf("runner instance changed from %q to %q; restart the runner", first.Instance, resp.Instance)
		}
		r.handle(ctx, resp)
	}
	return nil
}

func (r *Runner) checkIsolation(ctx context.Context, rt runtime.Runtime) error {
	ictx, cancel := context.WithTimeout(ctx, isolationLimit)
	defer cancel()
	err := rt.CheckIsolation(ictx)
	if err != nil && ctx.Err() == nil {
		r.log.Error("network isolation is not enforced; taking no tasks until a re-check passes", "error", err)
	}
	return err
}

// checkData checks the shared data servers that are configured; until it
// passes, like the isolation check, the runner takes no tasks.
func (r *Runner) checkData(ctx context.Context) error {
	var errs []error
	if r.opt.Postgres != nil {
		major, err := r.opt.Postgres.Check(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("shared Postgres: %w", err))
		} else {
			r.mu.Lock()
			r.pgMajor = major
			r.mu.Unlock()
		}
	}
	if r.opt.MinIO != nil {
		if err := r.opt.MinIO.Check(ctx); err != nil {
			errs = append(errs, fmt.Errorf("shared MinIO: %w", err))
		}
	}
	err := errors.Join(errs...)
	if err != nil && ctx.Err() == nil {
		r.log.Error("a shared data server failed its check; taking no tasks until a re-check passes", "error", err)
	}
	return err
}

// recheck repeats a failed isolation or data check (a slow image pull or an
// API blip fails it too) with a growing pause, until both pass.
func (r *Runner) recheck(ctx context.Context, rt runtime.Runtime) {
	defer r.wg.Done()
	wait := r.isolationRetry
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		r.mu.Lock()
		iso, dataErr := r.isolation, r.dataErr
		r.mu.Unlock()
		if iso != nil {
			iso = r.checkIsolation(ctx, rt)
		}
		if dataErr != nil {
			dataErr = r.checkData(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		r.isolation, r.dataErr = iso, dataErr
		r.mu.Unlock()
		if iso == nil && dataErr == nil {
			r.log.Info("network isolation is enforced and the data servers answer; taking tasks")
			r.kickAll(ctx)
			return
		}
		wait = min(wait*2, isolationMax)
	}
}

// pollRetry polls until it succeeds, backing off 1 s doubling to 30 s.
func (r *Runner) pollRetry(ctx context.Context, req runnerapi.PollRequest) (runnerapi.PollResponse, error) {
	wait := time.Second
	for {
		resp, err := r.opt.API.Poll(ctx, req)
		if err == nil {
			r.mu.Lock()
			r.polled, r.pollErr = true, ""
			r.mu.Unlock()
			return resp, nil
		}
		if ctx.Err() != nil {
			return resp, ctx.Err()
		}
		if errors.Is(err, ErrProtocol) {
			r.log.Error("the API speaks another runner protocol; update the runner or shiplog", "error", err)
		} else {
			r.log.Warn("poll failed", "error", err, "retry_in", wait.String())
		}
		r.mu.Lock()
		r.pollErr = err.Error()
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return resp, ctx.Err()
		case <-time.After(wait):
		}
		wait = min(wait*2, 30*time.Second)
	}
}

func (r *Runner) every(ctx context.Context, d time.Duration, now bool, f func(context.Context)) {
	defer r.wg.Done()
	if now {
		f(ctx)
	}
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f(ctx)
		}
	}
}

func (r *Runner) maxTasks() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isolation != nil || r.dataErr != nil {
		return 0
	}
	return r.opt.MaxTasks
}

// since is the largest generation ever seen, so the API holds the poll until
// something newer exists. It is at least 1 (the smallest generation): the
// API answers since 0, a runner's first poll, at once, so a runner without
// tasks would otherwise poll in a tight loop.
func (r *Runner) since() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return max(r.seen, 1)
}

// stale reports whether a later poll answer changed or dropped the task
// since this pass read it; the pass then stops and the next one takes over.
func (r *Runner) stale(t task) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.latest[t.ID]
	return !ok || cur.Generation != t.Generation || cur.Desired != t.Desired
}

var commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

func validID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.String() == id
}

// check validates a poll entry before anything uses it in a path, a name or
// a signature.
func check(t runnerapi.Task) (task, error) {
	switch {
	case !validID(t.ID):
		return task{}, errors.New("bad id")
	case t.Desired != runnerapi.DesiredRunning && t.Desired != runnerapi.DesiredDeleted:
		return task{}, fmt.Errorf("bad desired %q", t.Desired)
	case !runnerapi.ValidHost(t.PreviewHost):
		return task{}, fmt.Errorf("bad preview host %q", t.PreviewHost)
	case !commitRe.MatchString(t.Commit):
		return task{}, errors.New("bad commit")
	}
	key, err := base64.StdEncoding.DecodeString(t.PreviewKey)
	if err != nil || len(key) != 32 {
		return task{}, errors.New("bad preview key")
	}
	return task{Task: t, key: key}, nil
}

// handle takes a poll answer as the whole truth: tasks missing from it are
// forgotten (never touched), every listed task is reconciled.
func (r *Runner) handle(ctx context.Context, resp runnerapi.PollResponse) {
	next := make(map[string]task, len(resp.Tasks))
	for _, t := range resp.Tasks {
		v, err := check(t)
		if err != nil {
			r.log.Error("ignoring a task the API sent", "task", t.ID, "error", err)
			continue
		}
		next[v.ID] = v
	}
	r.mu.Lock()
	for id, ts := range r.states {
		nt, ok := next[id]
		if (!ok || nt.Desired == runnerapi.DesiredDeleted) && ts.stopFetch != nil {
			ts.stopFetch() // no use finishing a download nobody wants
		}
		if !ok {
			if ts.host != "" {
				r.opt.Routes.Remove(ts.host)
			}
			delete(r.states, id)
			r.forget(id)
		}
	}
	for _, t := range next {
		r.seen = max(r.seen, t.Generation)
	}
	for id, t := range next {
		if _, ok := r.states[id]; !ok {
			r.states[id] = &taskState{state: t.State, jobGen: map[string]int64{}}
		}
	}
	r.latest = next
	r.mu.Unlock()
	r.syncTurns(ctx)
	r.kickAll(ctx)
}

func (r *Runner) kickAll(ctx context.Context) {
	r.mu.Lock()
	ids := make([]string, 0, len(r.latest))
	for id := range r.latest {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		r.kick(ctx, id)
	}
}

// kick reconciles a task in its own goroutine. A task already being
// reconciled is marked to run once more when that pass ends.
func (r *Runner) kick(ctx context.Context, id string) {
	r.mu.Lock()
	if _, ok := r.latest[id]; !ok || ctx.Err() != nil {
		r.mu.Unlock()
		return
	}
	if r.running[id] {
		r.dirty[id] = true
		r.mu.Unlock()
		return
	}
	r.running[id] = true
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		// done ends this worker; it runs under mu, so a kick arriving at the
		// same time either sets dirty before or starts a new worker after.
		done := func() {
			delete(r.running, id)
			delete(r.dirty, id)
		}
		select {
		case r.sem <- struct{}{}:
		case <-ctx.Done():
			r.mu.Lock()
			done()
			r.mu.Unlock()
			return
		}
		defer func() { <-r.sem }()
		for {
			r.mu.Lock()
			t, ok := r.latest[id]
			ts := r.states[id]
			delete(r.dirty, id)
			if !ok || ctx.Err() != nil {
				done()
				r.mu.Unlock()
				return
			}
			r.mu.Unlock()
			r.reconcile(ctx, t, ts)
			r.mu.Lock()
			if _, still := r.latest[id]; !still && ts.host != "" {
				// Dropped from the poll while this pass ran.
				r.opt.Routes.Remove(ts.host)
			}
			again := r.dirty[id]
			if !again {
				done()
			}
			r.mu.Unlock()
			if !again {
				return
			}
		}
	}()
}

// after reconciles the task again in d, unless a timer is already set.
func (r *Runner) after(ctx context.Context, d time.Duration, id string, ts *taskState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ts.timerSet {
		return
	}
	ts.timerSet = true
	time.AfterFunc(d, func() {
		r.mu.Lock()
		ts.timerSet = false
		r.mu.Unlock()
		r.kick(ctx, id)
	})
}

func (r *Runner) reconcile(ctx context.Context, t task, ts *taskState) {
	r.mu.Lock()
	rt, inst, checked := r.rt, r.instance, r.checked
	blocked := r.isolation != nil || r.dataErr != nil
	r.mu.Unlock()
	if !checked {
		return
	}
	ns := runtime.Namespace(inst, t.ID)
	if t.Desired == runnerapi.DesiredDeleted {
		r.reconcileDelete(ctx, rt, t, ts, inst, ns)
		return
	}
	if blocked {
		return
	}
	if (ts.state == runnerapi.StateFailed || ts.state == runnerapi.StateNeedsApproval) && ts.doneGen == t.Generation {
		return // waits for a change: approval or delete
	}

	// 1. Code and preview.yml.
	if ts.state == runnerapi.StateQueued {
		if !r.setState(ctx, t, ts, runnerapi.StatePreparing, "", "Fetching the code at "+t.Commit[:12], nil) {
			r.after(ctx, r.retryAfter, t.ID, ts)
			return
		}
	}
	if ts.body == nil {
		fctx, stop := context.WithCancel(ctx)
		r.mu.Lock()
		ts.stopFetch = stop
		r.mu.Unlock()
		path, err := r.cache.fetch(fctx, t.ID, r.opt.API.Code)
		r.mu.Lock()
		ts.stopFetch = nil
		r.mu.Unlock()
		stop()
		switch {
		case err == nil:
		case r.stale(t):
			return
		case ts.state == runnerapi.StateStarting || ts.state == runnerapi.StateReady:
			// Running before this runner (re)started lost its cache: the
			// pods still serve, so keep retrying instead of failing it.
			r.refetch(ctx, t, ts, err)
			return
		case errors.Is(err, errCacheFull):
			// Not the task's fault; it waits, queued, until room frees up.
			r.setState(ctx, t, ts, runnerapi.StatePreparing, cut(err.Error()), "", nil)
			r.after(ctx, r.retryAfter, t.ID, ts)
			return
		case isPermanent(err):
			r.fail(ctx, t, ts, err.Error())
			return
		default:
			r.passing(ctx, t, ts, err)
			return
		}
		body, err := readConfigFile(path)
		switch {
		case errors.Is(err, errNoConfig):
			r.fail(ctx, t, ts, fmt.Sprintf("no %s at %s", config.Path, t.Commit))
			return
		case err != nil:
			r.fail(ctx, t, ts, err.Error())
			return
		case !utf8.Valid(body):
			r.fail(ctx, t, ts, config.Path+" is not UTF-8 text")
			return
		}
		ts.body = body
	}

	// 2. Parse.
	cfg, err := r.parse(ts.body)
	if err == nil {
		err = reserved(cfg)
	}
	if err != nil {
		r.fail(ctx, t, ts, err.Error())
		return
	}

	// 3. Approval of this exact file.
	sum := sha256.Sum256(ts.body)
	hash := hex.EncodeToString(sum[:])
	if !slices.Contains(t.ApprovedConfigs, hash) {
		r.dropRoute(ts)
		if r.setState(ctx, t, ts, runnerapi.StateNeedsApproval, "Waiting for an owner or admin to approve "+config.Path, "",
			&runnerapi.Config{SHA256: hash, Body: string(ts.body)}) {
			ts.doneGen = t.Generation
		}
		return
	}

	// 4. Secrets, prepare and data (milestone 1b).
	vals, ok := r.steps(ctx, rt, t, ts, cfg, hash, inst, ns)
	if !ok {
		return
	}

	// 5. Ensure.
	spec, public, err := r.spec(t, cfg, inst, ns, vals)
	if err != nil {
		r.fail(ctx, t, ts, err.Error())
		return
	}
	if ts.ensuredGen != t.Generation {
		if r.stale(t) {
			return // deleted or changed meanwhile: create nothing for it
		}
		if err := rt.Ensure(ctx, spec); err != nil {
			r.passing(ctx, t, ts, fmt.Errorf("create the preview: %w", err))
			return
		}
		ts.ensuredGen, ts.startedAt, ts.services = t.Generation, time.Now(), spec.Services
	}
	ts.host = t.PreviewHost
	r.opt.Routes.Put(t.PreviewHost, proxy.Route{Address: rt.Address(ns, public.Name, public.Port), Key: t.key})
	if ts.state != runnerapi.StateReady && (ts.state != runnerapi.StateStarting || ts.detail != "") {
		if !r.setState(ctx, t, ts, runnerapi.StateStarting, "", "Starting "+serviceNames(spec), nil) {
			r.after(ctx, r.retryAfter, t.ID, ts)
			return
		}
	}

	// 6. Status.
	st, err := rt.Status(ctx, ns)
	if err != nil {
		r.passing(ctx, t, ts, fmt.Errorf("read the preview status: %w", err))
		return
	}
	if !st.Exists {
		ts.ensuredGen = 0 // removed behind our back: create it again
		r.after(ctx, r.startRecheck, t.ID, ts)
		return
	}
	if len(st.Problems) > 0 {
		r.fail(ctx, t, ts, strings.Join(st.Problems, "; "))
		return
	}
	ts.failures = 0
	if t.Agent != nil {
		// The agent does not hold back ready; turns wait for it.
		r.setAgent(ctx, t.ID, st.Ready[agentService], r.agentNote(t, spec.Services))
		if !st.Ready[agentService] {
			r.after(ctx, r.startRecheck, t.ID, ts)
		}
	}
	var late []string
	waiting := false
	for _, s := range spec.Services {
		if st.Ready[s.Name] {
			continue
		}
		// The agent does not hold back ready, but one that never starts
		// (a missing image) fails the task instead of leaving its
		// messages queued without a word.
		waiting = waiting || s.Name != agentService
		if time.Since(ts.startedAt) > time.Duration(s.ReadySecs)*time.Second {
			late = append(late, fmt.Sprintf("%s: not ready after %ds", s.Name, s.ReadySecs))
		}
	}
	switch {
	case len(late) > 0:
		r.fail(ctx, t, ts, strings.Join(append(late, st.Waiting...), "; "))
	case waiting:
		r.after(ctx, r.startRecheck, t.ID, ts)
	case !r.setState(ctx, t, ts, runnerapi.StateReady, "", "Preview is ready", nil):
		r.after(ctx, r.retryAfter, t.ID, ts)
	}
}

func (r *Runner) reconcileDelete(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, inst, ns string) {
	r.dropRoute(ts)
	r.agentDown(t.ID)
	if ts.state != runnerapi.StateDeleting {
		if !r.setState(ctx, t, ts, runnerapi.StateDeleting, "", "Removing the preview", nil) {
			r.after(ctx, r.retryAfter, t.ID, ts)
			return
		}
	}
	if r.turnBusy(t.ID) {
		r.after(ctx, r.deleteRecheck, t.ID, ts) // the turn is stopped before the namespace goes
		return
	}
	gone, err := rt.Delete(ctx, ns)
	if err != nil {
		r.log.Warn("delete preview", "task", t.ID, "namespace", ns, "error", err)
		ts.failures++
		if ts.failures >= maxFailures {
			// Show what holds it; keep trying.
			r.setState(ctx, t, ts, runnerapi.StateDeleting, cut("could not delete namespace "+ns+": "+err.Error()), "", nil)
		}
		r.after(ctx, r.deleteRecheck, t.ID, ts)
		return
	}
	if !ts.dataGone {
		if err := r.deleteData(ctx, inst, t.ID); err != nil {
			r.log.Warn("delete the task's data", "task", t.ID, "error", err)
			ts.failures++
			if ts.failures >= maxFailures {
				r.setState(ctx, t, ts, runnerapi.StateDeleting, cut("could not delete "+err.Error()), "", nil)
			}
			r.after(ctx, r.deleteRecheck, t.ID, ts)
			return
		}
		ts.dataGone, ts.failures = true, 0
	}
	if !gone {
		r.after(ctx, r.deleteRecheck, t.ID, ts)
		return
	}
	if err := r.cache.remove(t.ID); err != nil {
		r.log.Warn("remove cached code", "task", t.ID, "error", err)
	}
	r.mu.Lock()
	r.forget(t.ID)
	r.mu.Unlock()
	if !r.setState(ctx, t, ts, runnerapi.StateClosed, "", "Preview removed", nil) {
		r.after(ctx, r.retryAfter, t.ID, ts)
	}
}

func (r *Runner) dropRoute(ts *taskState) {
	if ts.host != "" {
		r.opt.Routes.Remove(ts.host)
		ts.host = ""
	}
}

// fail reports failed; the task is not retried until its generation changes.
func (r *Runner) fail(ctx context.Context, t task, ts *taskState, detail string) {
	r.dropRoute(ts)
	r.agentDown(t.ID)
	ts.failures = 0
	r.mu.Lock()
	for k, o := range r.locks {
		if o == t.ID {
			delete(r.locks, k) // others may build what this task could not
		}
	}
	delete(r.uploads, t.ID) // a Job still running cannot write over another's build
	r.mu.Unlock()
	if r.setState(ctx, t, ts, runnerapi.StateFailed, cut(detail), "", nil) {
		ts.doneGen = t.Generation
	} else {
		r.after(ctx, r.retryAfter, t.ID, ts)
	}
}

// refetch retries the code download of a task that was already running,
// without failing it; after maxFailures in a row its detail says why the
// preview cannot be opened yet.
func (r *Runner) refetch(ctx context.Context, t task, ts *taskState, err error) {
	if ctx.Err() != nil {
		return
	}
	ts.failures++
	r.log.Warn("download code of a running preview", "task", t.ID, "attempt", ts.failures, "error", err)
	if ts.failures >= maxFailures {
		r.setState(ctx, t, ts, ts.state, cut("The runner restarted and cannot download the code again yet: "+err.Error()), "", nil)
	}
	r.after(ctx, r.retryAfter, t.ID, ts)
}

// passing handles an error that may go away (API or cluster down): retry,
// and fail the task after maxFailures in a row.
func (r *Runner) passing(ctx context.Context, t task, ts *taskState, err error) {
	if ctx.Err() != nil || r.stale(t) {
		return // the next pass, already kicked, takes over
	}
	ts.failures++
	r.log.Warn("reconcile", "task", t.ID, "attempt", ts.failures, "error", err)
	if ts.failures >= maxFailures {
		r.fail(ctx, t, ts, err.Error())
		return
	}
	r.after(ctx, r.retryAfter, t.ID, ts)
}

// setState reports a state change with one timeline event; it reports
// nothing when state and detail are unchanged and no config is sent.
func (r *Runner) setState(ctx context.Context, t task, ts *taskState, state, detail, msg string, cfg *runnerapi.Config) bool {
	detail, msg = cut(ts.redact(detail)), ts.redact(msg)
	if ts.state == state && ts.detail == detail && cfg == nil {
		return true
	}
	if t.Desired == runnerapi.DesiredRunning && r.stale(t) {
		return false // a pass that began before a delete reports nothing more
	}
	level := "info"
	switch state {
	case runnerapi.StateFailed:
		level = "error"
	case runnerapi.StateDeleting:
		if detail != "" {
			level = "warn"
		}
	}
	if msg == "" {
		msg = detail
	}
	err := r.opt.API.Report(ctx, t.ID, runnerapi.StateReport{
		State: state, Detail: detail, Config: cfg,
		Events: []runnerapi.Event{{At: time.Now().UTC(), Level: level, Message: cut(msg)}},
	})
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("report state", "task", t.ID, "state", state, "error", err)
		}
		return false
	}
	r.log.Info("task state", "task", t.ID, "state", state, "detail", detail)
	ts.state, ts.detail = state, detail
	return true
}

// spec builds the runtime spec and returns the public service.
func (r *Runner) spec(t task, cfg *config.Config, inst, ns string, vals config.Values) (runtime.Spec, config.Service, error) {
	agentMiB := 0
	if t.Agent != nil {
		agentMiB = r.opt.AgentMemoryMiB
	}
	svcs, public, err := r.services(cfg, r.image(cfg), vals, agentMiB)
	if err != nil {
		return runtime.Spec{}, config.Service{}, err
	}
	if t.Agent != nil {
		a, err := r.agentService(t)
		if err != nil {
			return runtime.Spec{}, config.Service{}, err
		}
		svcs = append(svcs, a)
	}
	s := r.baseSpec(t, cfg, inst, ns)
	s.Services = svcs
	return s, public, nil
}

// baseSpec is the task's Spec without services or Jobs.
func (r *Runner) baseSpec(t task, cfg *config.Config, inst, ns string) runtime.Spec {
	s := runtime.Spec{
		Instance:  inst,
		TaskID:    t.ID,
		Namespace: ns,
		CodeURL:   r.opt.CodeBase + "/code/" + t.ID + "/" + runnerapi.Derive(t.key, "code"),
		Limits:    runtime.Limits{MemoryMiB: r.opt.TaskMemoryMiB, CPUMilli: r.opt.TaskCPUMilli, Pods: taskPods, DiskMiB: taskDiskMiB},
	}
	if cfg.Prepare != nil {
		// Fixed per task, so pods do not change when the archive is
		// (re)built; it serves whichever archive is assigned to the task.
		s.PreparedURL = r.opt.CodeBase + "/prepared/" + t.ID + "/" + runnerapi.Derive(t.key, "prepared")
	}
	return s
}

// services are the config's services with their final env, plus the
// task's Redis, and the public one. Their memory, with extraMiB (the
// agent's), must fit the task's.
func (r *Runner) services(cfg *config.Config, image string, vals config.Values, extraMiB int) ([]runtime.Service, config.Service, error) {
	env, err := cfg.Env(vals)
	if err != nil {
		return nil, config.Service{}, err
	}
	var public config.Service
	total := extraMiB
	svcs := make([]runtime.Service, 0, len(cfg.Services)+1)
	for _, s := range cfg.Services {
		if s.Public {
			public = s
		}
		total += s.MemoryMiB
		svcs = append(svcs, runtime.Service{
			Name: s.Name, Image: image, Run: s.Run, Dir: s.Dir, Port: s.Port,
			ReadyPath: s.Ready, ReadySecs: int(s.ReadyTimeout / time.Second),
			Env: env[s.Name], MemoryMiB: s.MemoryMiB,
		})
	}
	if rd := cfg.Data.Redis; rd != nil {
		total += redisMemoryMiB
		svcs = append(svcs, runtime.Service{
			Name: "redis", Image: fmt.Sprintf("redis:%d-alpine", rd.Version), NoCode: true, Port: redisPort,
			Run:       "redis-server --save '' --appendonly no --maxmemory 64mb --maxmemory-policy allkeys-lru --protected-mode no",
			ReadySecs: redisReadySecs, Env: map[string]string{}, MemoryMiB: redisMemoryMiB,
		})
	}
	if public.Name == "" {
		return nil, config.Service{}, errors.New(config.Path + ": no public service")
	}
	if total > r.opt.TaskMemoryMiB {
		return nil, config.Service{}, fmt.Errorf("the services need %d MiB of memory; this runner allows %d MiB per preview", total, r.opt.TaskMemoryMiB)
	}
	return svcs, public, nil
}

func serviceNames(s runtime.Spec) string {
	n := make([]string, len(s.Services))
	for i, v := range s.Services {
		n[i] = v.Name
	}
	return strings.Join(n, ", ")
}

// repair lists this instance's namespaces and reports those whose task the
// API did not list. It never deletes them: only a record plus a mark allows
// deleting.
func (r *Runner) repair(ctx context.Context) {
	r.mu.Lock()
	rt, inst := r.rt, r.instance
	r.mu.Unlock()
	r.repairData(ctx, inst)
	r.mu.Lock()
	inUse := map[string]bool{}
	for _, p := range r.prepared {
		inUse[p] = true
	}
	n := r.cache.dropUnused(time.Now().Add(-preparedMaxIdle), inUse)
	r.mu.Unlock()
	if len(n) > 0 {
		r.log.Info("repair: dropped prepared archives unused for 7 days", "archives", n)
	}
	found, err := rt.List(ctx, inst)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("repair: list namespaces", "error", err)
		}
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unknown := []string{}
	for _, f := range found {
		// Namespaces being deleted (closed tasks, the isolation probe) are
		// on their way out, not leaks.
		if f.Deleting || f.TaskID == runtime.ProbeTask {
			continue
		}
		if _, ok := r.latest[f.TaskID]; !ok {
			unknown = append(unknown, f.Namespace)
			r.log.Warn("namespace unknown, not deleted", "namespace", f.Namespace, "task", f.TaskID)
		}
	}
	slices.Sort(unknown)
	r.unknown = unknown
}

// repairData lists the task data on the shared servers: data of tasks the
// API did not list is shown on /readyz, never deleted; stale templates
// (data.Template.Stale) are dropped unless this runner is building them.
func (r *Runner) repairData(ctx context.Context, inst string) {
	r.mu.Lock()
	known := map[string]bool{}
	for id := range r.latest {
		known[id] = true
		known[data.TaskAccessKey(inst, id)] = true
	}
	r.mu.Unlock()
	unknown := []string{}
	listed := true
	if pg := r.opt.Postgres; pg != nil {
		ids, tpls, err := pg.List(ctx, inst)
		if err != nil {
			listed = false
			r.log.Warn("repair: list databases", "error", err)
		}
		for _, id := range ids {
			if !known[id] {
				unknown = append(unknown, "database "+data.TaskDatabase(inst, id))
			}
		}
		now := time.Now()
		for _, tpl := range tpls {
			// Holding the build lock keeps a builder from starting while
			// the template is dropped; one building it now is skipped.
			if !tpl.Stale(now) || !r.lock("t:"+tpl.Name, "repair") {
				continue
			}
			if err := pg.DropTemplate(ctx, tpl.Name); err != nil {
				r.log.Warn("repair: drop a stale template", "template", tpl.Name, "error", err)
			} else {
				r.log.Info("repair: dropped a stale template", "template", tpl.Name)
			}
			r.unlock("t:"+tpl.Name, "repair")
		}
	}
	if mn := r.opt.MinIO; mn != nil {
		ids, keys, err := mn.List(ctx, inst)
		if err != nil {
			listed = false
			r.log.Warn("repair: list buckets", "error", err)
		}
		for _, id := range ids {
			if !known[id] {
				unknown = append(unknown, "bucket "+data.TaskBucket(inst, id))
			}
		}
		for _, k := range keys {
			if !known[k] {
				unknown = append(unknown, "MinIO login "+k)
			}
		}
	}
	for _, u := range unknown {
		r.log.Warn("task data unknown, not deleted", "data", u)
	}
	slices.Sort(unknown)
	r.mu.Lock()
	if listed || len(unknown) > 0 {
		r.unknownData = unknown
	}
	r.mu.Unlock()
}

// cut keeps s within the API's 2000-character limit, on a rune boundary,
// without NUL, which Postgres refuses in text.
func cut(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if utf8.RuneCountInString(s) <= maxDetail {
		return s
	}
	return string([]rune(s)[:maxDetail-1]) + "…"
}

// CodeHandler serves cached code to task pods.
func (r *Runner) CodeHandler() http.Handler {
	return &codeServer{
		cache: r.cache,
		key: func(id string) ([]byte, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			t, ok := r.latest[id]
			return t.key, ok
		},
		prepared: func(id string) string {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.prepared[id]
		},
		upload: func(id string) *upload {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.uploads[id]
		},
	}
}

// HealthHandler serves /livez and /readyz. Ready means the API answered and
// the cluster enforces network rules; details name unknown namespaces.
func (r *Runner) HealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		httputil.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": r.opt.Version})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		r.mu.Lock()
		iso := "not checked yet"
		if r.checked {
			iso = "ok"
			if r.isolation != nil {
				iso = "failed: " + r.isolation.Error()
			}
		}
		dataCheck := "not configured"
		switch {
		case r.opt.Postgres == nil && r.opt.MinIO == nil:
		case !r.checked:
			dataCheck = "not checked yet"
		case r.dataErr != nil:
			dataCheck = "failed: " + r.dataErr.Error()
		default:
			dataCheck = "ok"
		}
		d := map[string]any{
			"version":            r.opt.Version,
			"isolation":          iso,
			"data_servers":       dataCheck,
			"last_poll_error":    r.pollErr,
			"unknown_namespaces": append([]string{}, r.unknown...),
			"unknown_data":       append([]string{}, r.unknownData...),
		}
		ready := r.polled && r.checked && r.isolation == nil && r.dataErr == nil
		r.mu.Unlock()
		if !ready {
			httputil.WriteErrorWithData(w, http.StatusServiceUnavailable, "not ready", d)
			return
		}
		httputil.WriteJSON(w, http.StatusOK, d)
	})
	return mux
}

// permanentError marks an error that retrying cannot fix.
type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

func permanent(err error) error { return permanentError{err} }

func isPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}
