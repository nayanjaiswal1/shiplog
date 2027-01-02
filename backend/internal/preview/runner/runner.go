// Package runner is shiplog-runner's control loop: it polls the API for the
// tasks assigned to this runner and makes the cluster match each one, one
// goroutine per task at a time. It never touches a task the API did not list.
package runner

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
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
	taskPods = 20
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
	// MaxMemoryMiB is the memory all tasks of this runner may use; 0 = no
	// limit but MaxTasks (milestone 3, told to the API on each poll).
	MaxMemoryMiB int
	// PostgresImage ({version} replaced) and MinIOImage run a task's data
	// containers; "" = DefaultPostgresImage, DefaultMinIOImage.
	PostgresImage, MinIOImage string
	TaskCPUMilli              int
	DataDir                   string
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
	// Milestone 6. RepoCacheMiB bounds the bare repo cache under
	// DataDir/repos; 0 turns it off (code comes from PathCode only).
	RepoCacheMiB int
	// ImageMaxAge: a shared project image older than this is rebuilt in
	// the background; 0 = DefaultImageMaxAge.
	ImageMaxAge time.Duration
	// PoolSize waiting workspaces per pool target (0 turns the pool off),
	// at most PoolMax in all.
	PoolSize, PoolMax int
}

// DefaultImageMaxAge is SHIPLOG_IMAGE_MAX_AGE's default.
const DefaultImageMaxAge = 168 * time.Hour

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
	unpackedAt    time.Time // last seen unpacking its code and packages
	body          []byte    // preview.yml at the commit, read once
	host          string    // preview host with a route in the proxy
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

	// Milestone 5, the worker's.
	commit    string     // commit of the code in the cache and in ts.body
	push      *pushState // the push in progress
	pushEnded int64      // last push this runner ended; ids only grow
	forkNoted bool       // the fork's no-secrets event was sent

	// Milestone 3. plan is the worker's; the rest is under Runner.mu, read
	// by the backend route, the turns and other tasks' workers.
	plan   *taskPlan
	shown  string         // state, as last reported
	cfg    *config.Config // the planned config
	ports  map[string]int // a shared backend's services it serves, by name
	paused bool           // growing: the backend route answers 503
	grew   bool           // PathGrow was sent

	// Milestone 6. ns, wakeReq and pooled are under Runner.mu; the rest is
	// the worker's.
	ns            string     // namespace of a taken waiting workspace, until the poll carries it
	pooled        bool       // the task took a waiting workspace
	taking        *workspace // taken, the report of it not yet answered
	wakeReq       bool       // a visit or the backend route asked to wake it
	asleep        bool       // its code services are (to be) scaled to zero
	ensuredAsleep bool       // what the last full Ensure applied
	sleepWhy      string     // the timeline line of the sleep
	idleFrom      time.Time  // the idle clock starts here (ready, woken)
	begunAt       time.Time  // this runner started it (the ready event's time)
	refresh       *refresh   // the project image's refresh Job, nil when none

	releasing  bool  // failed before it was ever ready: remove it all, then give the slot back
	releaseGen int64 // the generation that failed
	released   bool  // the API took the task back (under Runner.mu)
}

// live reports a state whose preview runs or sleeps.
func live(state string) bool { return state == runnerapi.StateReady || state == runnerapi.StateAsleep }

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
	newPG                                                   func(context.Context, string) (data.Postgres, func(), error)
	newMinIO                                                func(endpoint, accessKey, secretKey string) (data.MinIO, error)

	ledger    *ledger
	flushKick chan struct{}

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
	pgExts    []string
	minioOK   bool  // the shared MinIO passed its check
	checked   bool  // CheckIsolation has run
	seen      int64 // largest generation in any poll answer
	polled    bool
	pollErr   string
	// leftovers are what carries this runner's mark but no listed task
	// explains: sent on every poll and shown, never deleted.
	leftovers []runnerapi.Leftover
	diskDue   map[string]bool    // tasks whose disk use the next pass measures
	locks     map[string]string  // build lock → task id holding it
	uploads   map[string]*upload // task id → its running prepare's upload
	prepared  map[string]string  // task id → its prepared archive
	agents    map[string]*agentState
	gwKeys    map[string]bool       // key ids given to the gateway
	bundles   map[string]*bundleRef // task id → its push's bundle

	// Milestone 6, under mu.
	repos      *repoCache            // nil when off
	refreshing map[string]string     // prepare key → the task whose Job rebuilds its image
	refreshBad map[string]time.Time  // prepare key → last failed refresh
	pool       map[string]*workspace // waiting workspaces by namespace
	targets    []runnerapi.PoolTarget
	heads      map[string]head // base branch heads by target
	poolKey    []byte          // derives the pool code routes' secrets
	poolBusy   bool            // a pool pass runs
	runCtx     context.Context // what wakes kick tasks with; set by listenWake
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
	if opt.PostgresImage == "" {
		opt.PostgresImage = DefaultPostgresImage
	}
	if opt.MinIOImage == "" {
		opt.MinIOImage = DefaultMinIOImage
	}
	l, err := openLedger(opt.DataDir)
	if err != nil {
		return nil, err
	}
	if opt.ImageMaxAge == 0 {
		opt.ImageMaxAge = DefaultImageMaxAge
	}
	var repos *repoCache
	if opt.RepoCacheMiB > 0 {
		if repos, err = newRepoCache(opt.DataDir, int64(opt.RepoCacheMiB)<<20); err != nil {
			return nil, err
		}
	}
	poolKey := make([]byte, 32)
	_, _ = rand.Read(poolKey) // never fails since Go 1.24
	return &Runner{
		repos: repos, refreshing: map[string]string{}, refreshBad: map[string]time.Time{},
		pool: map[string]*workspace{}, heads: map[string]head{}, poolKey: poolKey,
		opt: opt, log: opt.Log, cache: c, sem: make(chan struct{}, concurrency),
		startRecheck: startRecheck, deleteRecheck: deleteRecheck, retryAfter: retryAfter, isolationRetry: isolationRetry,
		turnTimeout: opt.TurnTimeout, reportEvery: reportEvery,
		parse: config.Parse, newPG: newPostgres, newMinIO: newMinIO,
		ledger: l, flushKick: make(chan struct{}, 1), leftovers: []runnerapi.Leftover{}, diskDue: map[string]bool{},
		latest: map[string]task{}, states: map[string]*taskState{},
		running: map[string]bool{}, dirty: map[string]bool{},
		locks: map[string]string{}, uploads: map[string]*upload{}, prepared: map[string]string{},
		agents: map[string]*agentState{}, gwKeys: map[string]bool{}, bundles: map[string]*bundleRef{},
	}, nil
}

var instanceRe = regexp.MustCompile(`^[a-z0-9]{1,8}$`)

// Run polls until ctx ends, then waits for running work to stop.
func (r *Runner) Run(ctx context.Context) error {
	defer r.wg.Wait()
	// The first poll takes no tasks; it tells the instance the runtime needs.
	first, err := r.pollRetry(ctx, r.pollRequest(0, 0))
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
	r.listenWake(ctx)
	r.handle(ctx, first)

	r.wg.Add(3)
	go r.flusher(ctx)
	go r.every(ctx, fullPass, false, r.kickAll)
	go r.every(ctx, repairEvery, true, r.repair)
	if iso != nil || dataErr != nil {
		r.wg.Add(1)
		go r.recheck(ctx, rt)
	}

	for ctx.Err() == nil {
		resp, err := r.pollRetry(ctx, r.pollRequest(r.maxTasks(), r.since()))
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

// pollRequest is one poll: this runner's limits, servers and leftovers.
func (r *Runner) pollRequest(maxTasks int, since int64) runnerapi.PollRequest {
	req := runnerapi.PollRequest{
		RunnerVersion: r.opt.Version, PreviewURL: r.opt.PreviewURL, MaxTasks: maxTasks, Since: since,
		MaxMemoryMiB: r.opt.MaxMemoryMiB, TaskMemoryMiB: r.opt.TaskMemoryMiB, Servers: r.servers(),
	}
	r.mu.Lock()
	req.Leftovers = slices.Clone(r.leftovers)
	req.Cache = r.cacheReport()
	req.Checks = r.checks()
	r.mu.Unlock()
	if req.Leftovers == nil {
		req.Leftovers = []runnerapi.Leftover{}
	}
	return req
}

// checks is the first-run checks the API shows (contract m7 §5); under mu.
func (r *Runner) checks() runnerapi.Checks {
	c := runnerapi.Checks{
		Isolation: checkResult(r.checked, r.isolation),
		Data:      runnerapi.CheckResult{Status: runnerapi.CheckSkipped},
	}
	if r.opt.Postgres != nil || r.opt.MinIO != nil {
		c.Data = checkResult(r.checked, r.dataErr)
	}
	return c
}

// checkResult is pending before the check ran, then ok or failed with the
// error as valid UTF-8 without NUL, cut to MaxCheckDetail bytes on a
// character boundary.
func checkResult(ran bool, err error) runnerapi.CheckResult {
	switch {
	case !ran:
		return runnerapi.CheckResult{Status: runnerapi.CheckPending}
	case err == nil:
		return runnerapi.CheckResult{Status: runnerapi.CheckOK}
	}
	d := strings.ReplaceAll(strings.ToValidUTF8(err.Error(), ""), "\x00", "")
	if n := runnerapi.MaxCheckDetail; len(d) > n {
		for n > 0 && !utf8.RuneStart(d[n]) {
			n--
		}
		d = d[:n]
	}
	return runnerapi.CheckResult{Status: runnerapi.CheckFailed, Detail: d}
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
		var exts []string
		if err == nil {
			exts, err = r.opt.Postgres.Extensions(ctx)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("shared Postgres: %w", err))
		} else {
			// plan.Data searches them in byte order.
			slices.Sort(exts)
			r.mu.Lock()
			r.pgMajor, r.pgExts = major, exts
			r.mu.Unlock()
		}
	}
	if r.opt.MinIO != nil {
		err := r.opt.MinIO.Check(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("shared MinIO: %w", err))
		}
		r.mu.Lock()
		r.minioOK = err == nil
		r.mu.Unlock()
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
	case t.Kind != runnerapi.KindTask && t.Kind != runnerapi.KindBackend && t.Kind != runnerapi.KindPR:
		return task{}, fmt.Errorf("bad kind %q", t.Kind)
	case t.Settings.Type != runnerapi.TypeFull && t.Settings.Type != runnerapi.TypeUI,
		t.Kind != runnerapi.KindTask && t.Settings.Type != runnerapi.TypeFull:
		return task{}, fmt.Errorf("bad type %q", t.Settings.Type)
	case t.Settings.MemoryMiB < plan.MinMemoryMiB || t.Settings.DiskMiB < plan.MinDiskMiB:
		return task{}, fmt.Errorf("bad memory %d or disk %d", t.Settings.MemoryMiB, t.Settings.DiskMiB)
	case t.Namespace != "" && !runnerapi.ValidNamespace(t.Namespace):
		return task{}, fmt.Errorf("bad namespace %q", t.Namespace)
	case (t.Settings.Type == runnerapi.TypeUI) != (t.BackendID != "") || (t.BackendID != "" && !validID(t.BackendID)):
		return task{}, fmt.Errorf("bad backend id %q", t.BackendID)
	}
	t.Settings.Normalize() // an API of M3 sends no rules or labels
	if t.Kind != runnerapi.KindTask {
		t.Agent, t.Push = nil, nil // a shared backend or PR preview runs no agent
	}
	if t.Push != nil && (t.Push.ID <= 0 || !runnerapi.ValidBranch(t.Push.Branch) || !commitRe.MatchString(t.Push.BaseCommit) ||
		(t.Push.Status != runnerapi.PushQueued && t.Push.Status != runnerapi.PushRunning)) {
		return task{}, fmt.Errorf("bad push %d", t.Push.ID)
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
		// Released, and claimed again before a poll without it: a new start.
		ok = ok && !(ts.released && nt.State == runnerapi.StateQueued)
		if (!ok || nt.Desired == runnerapi.DesiredDeleted) && ts.stopFetch != nil {
			ts.stopFetch() // no use finishing a download nobody wants
		}
		if !ok {
			// Its route and last visit (a shared backend has no route).
			r.opt.Routes.Remove(r.latest[id].PreviewHost)
			delete(r.states, id)
			r.forget(id)
		}
	}
	for _, t := range next {
		r.seen = max(r.seen, t.Generation)
	}
	for id, t := range next {
		if _, ok := r.states[id]; !ok {
			ts := &taskState{state: t.State, shown: t.State, jobGen: map[string]int64{}}
			if t.State == runnerapi.StateAsleep {
				// A restart keeps it asleep until a wake; the API may still
				// show a wake this runner did not finish.
				ts.asleep, ts.ensuredAsleep, ts.detail, ts.sleepWhy = true, true, runnerapi.WakingDetail, "Asleep; the runner restarted"
			}
			r.states[id] = ts
		}
	}
	r.latest = next
	r.targets = resp.Pool
	r.mu.Unlock()
	r.syncTurns(ctx)
	r.kickAll(ctx)
	r.poolSoon(ctx)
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
	r.mu.Lock()
	ns := r.nsOf(t)
	r.mu.Unlock()
	if t.Desired == runnerapi.DesiredDeleted {
		r.reconcileDelete(ctx, rt, t, ts, inst, ns)
		return
	}
	if blocked {
		return
	}
	// Once begun, a release ends even when the task changes meanwhile: the
	// API then queues it again.
	if ts.releasing || (t.Release && ts.state == runnerapi.StateFailed && ts.doneGen == t.Generation) {
		r.release(ctx, rt, t, ts, inst, ns)
		return
	}
	if (ts.state == runnerapi.StateFailed || ts.state == runnerapi.StateNeedsApproval) && ts.doneGen == t.Generation {
		return // waits for a change: approval or delete
	}

	// 1. Code and preview.yml. A PR preview's new commit replaces the
	// code in place (milestone 5): namespace, link and data stay.
	if ts.commit != t.Commit {
		if ts.commit != "" || t.Kind == runnerapi.KindPR {
			// The cache may hold another commit's code (a restart lost
			// which): only a PR preview's commit ever changes.
			if err := r.cache.removeCode(t.ID); err != nil {
				r.passing(ctx, t, ts, err)
				return
			}
		}
		if ts.commit != "" {
			if !r.setState(ctx, t, ts, runnerapi.StatePreparing, "", "Fetching the code at "+t.Commit[:12], nil) {
				r.after(ctx, r.retryAfter, t.ID, ts)
				return
			}
		}
		ts.body, ts.commit = nil, t.Commit
	}
	if ts.state == runnerapi.StateQueued {
		if ts.begunAt.IsZero() {
			ts.begunAt = time.Now()
		}
		// Milestone 6: a waiting workspace, then room for the task.
		pns, took, err := r.take(ctx, rt, t, ts, inst)
		if err != nil {
			r.after(ctx, r.retryAfter, t.ID, ts)
			return
		}
		r.evictPool(ctx, rt)
		if took {
			ns = pns
		} else {
			if !r.setState(ctx, t, ts, runnerapi.StatePreparing, "", "Fetching the code at "+t.Commit[:12], nil) {
				r.after(ctx, r.retryAfter, t.ID, ts)
				return
			}
		}
	}
	if ts.body == nil {
		fctx, stop := context.WithCancel(ctx)
		r.mu.Lock()
		ts.stopFetch = stop
		r.mu.Unlock()
		path, err := r.cache.fetch(fctx, t.ID, r.openCode(t, ts))
		r.mu.Lock()
		ts.stopFetch = nil
		r.mu.Unlock()
		stop()
		switch {
		case err == nil:
		case r.stale(t):
			return
		case ts.state == runnerapi.StateStarting || live(ts.state):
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

	// 3b. The data plan, and a UI-only task's shared backend (milestone 3).
	if !r.plan(ctx, t, ts, cfg) || !r.waitBackend(ctx, t, ts) {
		return
	}

	// 4. Secrets, prepare and data (milestone 1b).
	vals, ok := r.steps(ctx, rt, t, ts, cfg, hash, inst, ns)
	if !ok {
		return
	}

	// 5. Ensure.
	spec, public, err := r.spec(t, ts, cfg, inst, ns, vals)
	if err != nil {
		r.fail(ctx, t, ts, err.Error())
		return
	}
	// A push Job and a project image's refresh outlive generations: they
	// run beside the services.
	spec.Jobs = slices.DeleteFunc(slices.Clone(ts.jobs), func(j runtime.Job) bool {
		return (ts.push == nil || j.Name != pushJobName(ts.push.id)) && (ts.refresh == nil || j.Name != ts.refresh.name)
	})
	// Wake (milestone 6): a visit, a queued message or a push.
	if ts.asleep && r.wakeWanted(t, ts) {
		if !r.setState(ctx, t, ts, runnerapi.StateAsleep, runnerapi.WakingDetail, "Waking up", nil) {
			r.after(ctx, r.retryAfter, t.ID, ts)
			return
		}
		ts.asleep = false
	}
	r.mu.Lock()
	ts.wakeReq = false
	r.mu.Unlock()
	if ts.ensuredGen != t.Generation || ts.ensuredAsleep != ts.asleep {
		if r.stale(t) {
			return // deleted or changed meanwhile: create nothing for it
		}
		if err := r.ensure(ctx, rt, t, ts, spec); err != nil {
			r.passing(ctx, t, ts, fmt.Errorf("create the preview: %w", err))
			return
		}
		ts.ensuredGen, ts.ensuredAsleep, ts.startedAt, ts.services = t.Generation, ts.asleep, time.Now(), spec.Services
	}
	// A waking task (state still asleep) keeps answering the waking page
	// until it is ready (contracts §3.4): forwarding to services that are
	// still starting would show the proxy's error page, which does not reload.
	route := func() {
		if t.Kind != runnerapi.KindBackend { // a shared backend has no public link
			ts.host = t.PreviewHost
			r.opt.Routes.Put(t.PreviewHost, proxy.Route{Address: rt.Address(ns, public.Name, public.Port), Key: t.key,
				Asleep: ts.asleep || ts.state == runnerapi.StateAsleep})
		}
	}
	route()
	if ts.asleep {
		r.agentDown(t.ID)
		if ts.state != runnerapi.StateAsleep || ts.detail != "" {
			if !r.setState(ctx, t, ts, runnerapi.StateAsleep, "", ts.sleepWhy, nil) {
				r.after(ctx, r.retryAfter, t.ID, ts)
			}
		}
		return
	}
	if !live(ts.state) && (ts.state != runnerapi.StateStarting || ts.detail != "") {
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
	r.push(ctx, rt, t, ts, st, spec, st.Ready[agentService])
	if t.Agent != nil {
		// The agent does not hold back ready; turns wait for it.
		r.setAgent(ctx, t.ID, st.Ready[agentService], r.agentNote(t, spec.Services))
		if !st.Ready[agentService] {
			r.after(ctx, r.startRecheck, t.ID, ts)
		}
	}
	if st.Unpacking && time.Since(ts.startedAt) < unpackTimeout {
		ts.unpackedAt = time.Now()
	}
	began := ts.startedAt // ready_timeout is for the service's own start
	if ts.unpackedAt.After(began) {
		began = ts.unpackedAt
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
		if time.Since(began) > time.Duration(s.ReadySecs)*time.Second {
			late = append(late, fmt.Sprintf("%s: not ready after %ds", s.Name, s.ReadySecs))
		}
	}
	switch {
	case len(late) > 0:
		r.fail(ctx, t, ts, strings.Join(append(late, st.Waiting...), "; "))
		return
	case waiting:
		r.after(ctx, r.startRecheck, t.ID, ts)
		return
	}
	if ts.state != runnerapi.StateReady || ts.detail != "" {
		if !r.setState(ctx, t, ts, runnerapi.StateReady, "", r.readyEvent(ts), nil) {
			r.after(ctx, r.retryAfter, t.ID, ts)
			return
		}
		ts.idleFrom = time.Now() // ready, or awake again
		route()
	}
	r.checkDisk(ctx, rt, t, ts, ns)
	r.refreshImage(ctx, rt, t, ts, st)
	r.maybeSleep(ctx, t, ts)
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
	if !r.remove(ctx, rt, t, ts, inst, ns, func(detail string) {
		r.setState(ctx, t, ts, runnerapi.StateDeleting, cut(detail), "", nil)
	}) {
		return
	}
	if !r.setState(ctx, t, ts, runnerapi.StateClosed, "", "Preview removed", nil) {
		r.after(ctx, r.retryAfter, t.ID, ts)
	}
}

// release removes everything of a task that failed before it was ever ready
// and gives its slot back; the API keeps the task and its error.
func (r *Runner) release(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, inst, ns string) {
	r.mu.Lock()
	released := ts.released
	r.mu.Unlock()
	if released {
		return // until a poll without the task
	}
	if !ts.releasing {
		ts.releasing, ts.releaseGen = true, t.Generation
	}
	if !r.remove(ctx, rt, t, ts, inst, ns, func(string) {}) {
		return
	}
	if err := r.opt.API.Report(ctx, t.ID, runnerapi.StateReport{State: runnerapi.StateFailed, Detail: ts.detail, ReleasedGen: ts.releaseGen,
		Events: []runnerapi.Event{{At: time.Now().UTC(), Level: "info", Message: "Removed its containers and freed its slot"}}}); err != nil {
		if ctx.Err() == nil {
			r.log.Warn("release a failed task", "task", t.ID, "error", err)
		}
		r.after(ctx, r.retryAfter, t.ID, ts)
		return
	}
	r.mu.Lock()
	ts.released = true
	r.mu.Unlock()
}

// remove deletes the task's namespace, data and cached code, and reports
// whether all of it is gone; when not, it comes back by itself. problem gets
// what holds it after maxFailures.
func (r *Runner) remove(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, inst, ns string, problem func(detail string)) bool {
	if r.turnBusy(t.ID) {
		r.after(ctx, r.deleteRecheck, t.ID, ts) // the turn is stopped before the namespace goes
		return false
	}
	nsEntry, nsListed := r.ledger.get(t.ID, runnerapi.ResourceNamespace, ns)
	nsListed = nsListed && nsEntry.State != runnerapi.ResourceDeleted
	if nsListed && nsEntry.State != runnerapi.ResourceDeleting {
		if err := r.record(t, runnerapi.ResourceNamespace, ns, false, runnerapi.ResourceDeleting); err != nil {
			r.log.Warn("record a delete in the cleanup ledger", "task", t.ID, "error", err)
			r.after(ctx, r.deleteRecheck, t.ID, ts)
			return false
		}
	}
	gone, err := rt.Delete(ctx, ns)
	if err != nil {
		if nsListed {
			r.recordFailed(t, ts, runnerapi.ResourceNamespace, ns, false, runnerapi.ResourceDeleting, err)
		}
		r.log.Warn("delete preview", "task", t.ID, "namespace", ns, "error", err)
		ts.failures++
		if ts.failures >= maxFailures {
			// Show what holds it; keep trying.
			problem("could not delete namespace " + ns + ": " + err.Error())
		}
		r.after(ctx, r.deleteRecheck, t.ID, ts)
		return false
	}
	if !ts.dataGone {
		if err := r.deleteData(ctx, t, ts, inst); err != nil {
			r.log.Warn("delete the task's data", "task", t.ID, "error", err)
			ts.failures++
			if ts.failures >= maxFailures {
				problem("could not delete " + err.Error())
			}
			r.after(ctx, r.deleteRecheck, t.ID, ts)
			return false
		}
		ts.dataGone, ts.failures = true, 0
	}
	if !gone {
		r.after(ctx, r.deleteRecheck, t.ID, ts)
		return false
	}
	if nsListed {
		if err := r.record(t, runnerapi.ResourceNamespace, ns, false, runnerapi.ResourceDeleted); err != nil {
			r.log.Warn("record a delete in the cleanup ledger", "task", t.ID, "error", err)
			r.after(ctx, r.deleteRecheck, t.ID, ts)
			return false
		}
	}
	if err := r.cache.remove(t.ID); err != nil {
		r.log.Warn("remove cached code", "task", t.ID, "error", err)
	}
	r.mu.Lock()
	r.forget(t.ID)
	r.mu.Unlock()
	return true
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
	r.mu.Lock()
	ts.shown = state
	r.mu.Unlock()
	return true
}

// spec builds the runtime spec and returns the public service (none for a
// shared backend).
func (r *Runner) spec(t task, ts *taskState, cfg *config.Config, inst, ns string, vals config.Values) (runtime.Spec, config.Service, error) {
	agentMiB := 0
	if t.Agent != nil {
		agentMiB = r.opt.AgentMemoryMiB
	}
	svcs, public, err := r.services(t, ts.plan, cfg, r.image(cfg), vals, agentMiB)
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
		Limits:    runtime.Limits{MemoryMiB: t.Settings.MemoryMiB, CPUMilli: r.opt.TaskCPUMilli, Pods: taskPods, DiskMiB: t.Settings.DiskMiB},
	}
	// A new head refills a PR preview's /code in place; a taken waiting
	// workspace (milestone 6) refills once, from the base head to the
	// task's commit.
	if t.Kind == runnerapi.KindPR || ns != runtime.Namespace(inst, t.ID) {
		s.CodeVersion = t.Commit
	}

	if cfg.Prepare != nil {
		// Fixed per task, so pods do not change when the archive is
		// (re)built; it serves whichever archive is assigned to the task.
		s.PreparedURL = r.opt.CodeBase + "/prepared/" + t.ID + "/" + runnerapi.Derive(t.key, "prepared")
	}
	return s
}

// services are the config services the task runs (by its plan) with their
// final env and the task's extra env, then its Redis and data containers,
// and the public one. Their memory, with extraMiB (the agent's), must fit
// the task's.
func (r *Runner) services(t task, p *taskPlan, cfg *config.Config, image string, vals config.Values, extraMiB int) ([]runtime.Service, config.Service, error) {
	// Services the task does not run keep their port (for
	// ${services.<name>.url}) but their env is not filled: it may need data
	// this task does not have.
	only := *cfg
	only.Services = slices.Clone(cfg.Services)
	for i := range only.Services {
		if !p.run[only.Services[i].Name] {
			only.Services[i].Env = nil
		}
	}
	env, err := only.Env(vals)
	if err != nil {
		return nil, config.Service{}, err
	}
	var public config.Service
	total := extraMiB
	svcs := make([]runtime.Service, 0, len(cfg.Services)+3)
	for _, s := range cfg.Services {
		if !p.run[s.Name] {
			continue
		}
		if s.Public {
			public = s
		}
		e := env[s.Name]
		maps.Copy(e, t.Settings.Env)
		total += s.MemoryMiB
		svcs = append(svcs, runtime.Service{
			Name: s.Name, Image: image, Run: s.Run, Dir: s.Dir, Port: s.Port,
			ReadyPath: s.Ready, ReadySecs: int(s.ReadyTimeout / time.Second),
			Env: e, MemoryMiB: s.MemoryMiB,
		})
	}
	if rd := cfg.Data.Redis; rd != nil && p.mode(runnerapi.ChoiceRedis) == runnerapi.ModeContainer {
		total += redisMemoryMiB
		svcs = append(svcs, runtime.Service{
			Name: "redis", Image: fmt.Sprintf("redis:%d-alpine", rd.Version), NoCode: true, Port: redisPort,
			Run:       "redis-server --save '' --appendonly no --maxmemory 64mb --maxmemory-policy allkeys-lru --protected-mode no",
			ReadySecs: redisReadySecs, Env: map[string]string{}, MemoryMiB: redisMemoryMiB,
		})
	}
	for _, d := range r.dataContainers(t, cfg, p) {
		total += d.MemoryMiB
		svcs = append(svcs, d)
	}
	if public.Name == "" && t.Kind != runnerapi.KindBackend {
		return nil, config.Service{}, errors.New(config.Path + ": no public service")
	}
	if total > t.Settings.MemoryMiB {
		return nil, config.Service{}, fmt.Errorf("the services need %d MiB of memory; the task's memory setting is %d MiB", total, t.Settings.MemoryMiB)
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

// repair lists what carries this instance's mark (namespaces, and data on
// the shared servers) and keeps as leftovers what no listed task explains.
// It never deletes them: only a record plus a mark allows deleting. It also
// drops stale templates and archives, and has each ready task's disk use
// measured.
func (r *Runner) repair(ctx context.Context) {
	r.mu.Lock()
	rt, inst := r.rt, r.instance
	r.mu.Unlock()
	found := r.repairData(ctx, inst)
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
	nss, err := rt.List(ctx, inst)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("repair: list namespaces", "error", err)
		}
		found[runnerapi.ResourceNamespace] = nil
	}
	r.mu.Lock()
	var strays []string
	for _, f := range nss {
		// Namespaces being deleted (closed tasks, the isolation probe) are
		// on their way out, not leaks.
		if f.Deleting || f.TaskID == runtime.ProbeTask {
			continue
		}
		// A waiting workspace the runner does not hold (a restart) holds
		// no data, secret or work: deleted at once (milestone 6, the one
		// exception to "only a record allows deleting").
		if f.Pool != "" {
			if !r.poolHeld(f.Namespace) {
				strays = append(strays, f.Namespace)
			}
			continue
		}

		if _, ok := r.latest[f.TaskID]; !ok {
			found[runnerapi.ResourceNamespace] = append(found[runnerapi.ResourceNamespace], runnerapi.Leftover{
				Kind: runnerapi.ResourceNamespace, Name: f.Namespace, TaskID: f.TaskID})
		}
	}
	r.leftovers = mergeLeftovers(r.leftovers, found)
	for _, l := range r.leftovers {
		r.log.Warn("leftover with this runner's mark, not deleted", "kind", l.Kind, "name", l.Name, "task", l.TaskID)
	}
	ids := make([]string, 0, len(r.latest))
	for id := range r.latest {
		r.diskDue[id] = true
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, ns := range strays {
		r.log.Info("repair: deleting a waiting workspace this runner does not hold", "namespace", ns)
		if _, err := rt.Delete(ctx, ns); err != nil && ctx.Err() == nil {
			r.log.Warn("repair: delete a waiting workspace", "namespace", ns, "error", err)
		}
	}
	for _, id := range ids {
		r.kick(ctx, id)
	}
	r.poolSoon(ctx)
}

// mergeLeftovers is the new leftovers list: each kind listed now (a
// non-nil entry of found) replaces the old ones of that kind; a kind whose
// listing failed (nil) or was not listed keeps them. Sorted by kind and
// name, at most MaxLeftovers.
func mergeLeftovers(old []runnerapi.Leftover, found map[string][]runnerapi.Leftover) []runnerapi.Leftover {
	out := []runnerapi.Leftover{}
	for _, l := range old {
		if found[l.Kind] == nil {
			out = append(out, l)
		}
	}
	for _, ls := range found {
		out = append(out, ls...)
	}
	slices.SortFunc(out, func(a, b runnerapi.Leftover) int {
		return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name))
	})
	out = slices.CompactFunc(out, func(a, b runnerapi.Leftover) bool { return a.Kind == b.Kind && a.Name == b.Name })
	return out[:min(len(out), runnerapi.MaxLeftovers)]
}

// repairData lists the task data on the shared servers and returns, by
// kind, the data of tasks the API did not list (nil for a kind whose
// listing failed; missing without that server). Stale templates
// (data.Template.Stale) are dropped unless this runner is building them.
func (r *Runner) repairData(ctx context.Context, inst string) map[string][]runnerapi.Leftover {
	r.mu.Lock()
	known := map[string]bool{}
	for id := range r.latest {
		known[id] = true
		known[data.TaskAccessKey(inst, id)] = true
	}
	r.mu.Unlock()
	found := map[string][]runnerapi.Leftover{runnerapi.ResourceNamespace: {}}
	if pg := r.opt.Postgres; pg != nil {
		ids, tpls, err := pg.List(ctx, inst)
		dbs := []runnerapi.Leftover{}
		for _, id := range ids {
			if !known[id] {
				dbs = append(dbs, runnerapi.Leftover{Kind: runnerapi.ResourceDatabase, Name: data.TaskDatabase(inst, id), TaskID: id})
			}
		}
		if err != nil {
			dbs = nil
			r.log.Warn("repair: list databases", "error", err)
		}
		found[runnerapi.ResourceDatabase] = dbs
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
		buckets, logins := []runnerapi.Leftover{}, []runnerapi.Leftover{}
		for _, id := range ids {
			if !known[id] {
				buckets = append(buckets, runnerapi.Leftover{Kind: runnerapi.ResourceBucket, Name: data.TaskBucket(inst, id), TaskID: id})
			}
		}
		for _, k := range keys {
			if !known[k] {
				// A login carries only 10 hex of its task id.
				logins = append(logins, runnerapi.Leftover{Kind: runnerapi.ResourceLogin, Name: k})
			}
		}
		if err != nil {
			buckets, logins = nil, nil
			r.log.Warn("repair: list buckets", "error", err)
		}
		found[runnerapi.ResourceBucket], found[runnerapi.ResourceLogin] = buckets, logins
	}
	return found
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
	code := &codeServer{
		cache: r.cache,
		key: func(id string) ([]byte, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if t, ok := r.latest[id]; ok {
				return t.key, true
			}
			return r.poolKeyOf(id) // a waiting workspace (milestone 6)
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
		bundle: func(id string) *bundleRef {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.bundles[id]
		},
	}
	mux := http.NewServeMux()
	mux.Handle("/", code)
	mux.Handle("/backend/", http.HandlerFunc(r.serveBackend))
	return mux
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
			"version":         r.opt.Version,
			"isolation":       iso,
			"data_servers":    dataCheck,
			"last_poll_error": r.pollErr,
			"leftovers":       slices.Clone(r.leftovers),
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
