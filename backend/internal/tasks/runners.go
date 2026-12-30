package tasks

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/authtoken"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// Runner is a runner as the dashboard shows it.
type Runner struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Instance   string     `json:"instance"`
	Online     bool       `json:"online"`
	Version    string     `json:"version"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	MaxTasks   int        `json:"max_tasks"`
	OpenTasks  int        `json:"open_tasks"`
	CreatedAt  time.Time  `json:"created_at"`
	// Milestone 3: what the runner reported on its last poll, and the
	// memory of its open tasks.
	MaxMemoryMiB   int                  `json:"max_memory_mib"`
	TaskMemoryMiB  int                  `json:"task_memory_mib"`
	MemoryInUseMiB int                  `json:"memory_in_use_mib"`
	Servers        runnerapi.Servers    `json:"servers"`
	Leftovers      []runnerapi.Leftover `json:"leftovers"`
	// Milestone 4: Shared marks an install runner (no workspace). For one
	// seen by someone who is not an install admin, OpenTasks and
	// MemoryInUseMiB count only the caller's workspace and Leftovers is [].
	Shared    bool     `json:"shared"`
	Labels    []string `json:"labels"`
	Accepting bool     `json:"accepting"` // false: claims no new task
	CanEdit   bool     `json:"can_edit"`
	// Milestone 7: the runner's first-run checks from its last poll; zero
	// (statuses "") until a milestone 7 runner polls.
	Checks runnerapi.Checks `json:"checks"`
}

// normalise makes the runner's lists [] instead of null.
func (r *Runner) normalise() {
	if r.Servers.PostgresExtensions == nil {
		r.Servers.PostgresExtensions = []string{}
	}
	if r.Leftovers == nil {
		r.Leftovers = []runnerapi.Leftover{}
	}
	if r.Labels == nil {
		r.Labels = []string{}
	}
}

// RunnerPage is GET /api/runners.
type RunnerPage struct {
	Items      []Runner `json:"items"`
	NextCursor string   `json:"next_cursor"`
	// InstallAdmin: the caller may add and edit install runners.
	InstallAdmin bool `json:"install_admin"`
	// InstallRunners: the workspace lets install runners take its tasks.
	InstallRunners bool `json:"install_runners"`
}

// runnerSelect reads runners for member of workspace $1 ($3: whether they
// are an install admin): the workspace's own and every install runner. An
// install runner's counts cover only workspace $1's tasks and its leftovers
// (which name other workspaces' tasks) are hidden, unless $3.
const runnerSelect = `SELECT r.id::text, r.name, r.instance, COALESCE(r.last_seen_at > now() - $2::interval, false),
	        r.version, r.last_seen_at, r.max_tasks, u.n, r.created_at,
	        r.max_memory_mib, r.task_memory_mib, u.mem, r.servers,
	        CASE WHEN r.workspace_id IS NULL AND NOT $3::boolean THEN '[]'::jsonb ELSE r.leftovers END,
	        r.workspace_id IS NULL, r.labels, r.accepting, r.checks
	 FROM runners r
	 CROSS JOIN LATERAL (SELECT count(*) AS n, COALESCE(sum(t.memory_mib), 0) AS mem
	                     FROM tasks t WHERE t.runner_id = r.id AND t.state <> 'closed'
	                       AND (r.workspace_id IS NOT NULL OR $3::boolean OR t.workspace_id = $1)) u
	 WHERE (r.workspace_id = $1 OR r.workspace_id IS NULL)`

func scanRunner(row pgx.Row, cur workspaces.Current, installAdmin bool) (Runner, error) {
	var r Runner
	err := row.Scan(&r.ID, &r.Name, &r.Instance, &r.Online, &r.Version, &r.LastSeenAt, &r.MaxTasks, &r.OpenTasks, &r.CreatedAt,
		&r.MaxMemoryMiB, &r.TaskMemoryMiB, &r.MemoryInUseMiB, &r.Servers, &r.Leftovers, &r.Shared, &r.Labels, &r.Accepting, &r.Checks)
	r.normalise()
	r.CanEdit = canEditRunner(cur, installAdmin, r.Shared)
	return r, err
}

// canEditRunner: workspace runners by owners and admins, install runners
// by install admins (contracts m4 §5.1).
func canEditRunner(cur workspaces.Current, installAdmin, shared bool) bool {
	if shared {
		return installAdmin
	}
	return cur.CanManage()
}

// isInstallAdmin reports whether the user's GitHub account id is in
// SHIPLOG_INSTALL_ADMINS. It matches the immutable github_id, never the
// login: a login can be renamed and registered by someone else.
func (s *Service) isInstallAdmin(ctx context.Context, userID string) (bool, error) {
	if len(s.opts.InstallAdmins) == 0 {
		return false, nil
	}
	var githubID int64
	err := s.pool.QueryRow(ctx, `SELECT github_id FROM users WHERE id = $1`, userID).Scan(&githubID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("tasks: load github id: %w", err)
	}
	return slices.Contains(s.opts.InstallAdmins, githubID), nil
}

// ListRunners returns one page of the runners the workspace sees (its own
// and every install runner), newest first.
func (s *Service) ListRunners(ctx context.Context, cur workspaces.Current, userID string, p pagination.Params) (RunnerPage, error) {
	var out RunnerPage
	admin, err := s.isInstallAdmin(ctx, userID)
	if err != nil {
		return out, err
	}
	if err := s.pool.QueryRow(ctx, `SELECT install_runners FROM workspaces WHERE id = $1`, cur.ID).Scan(&out.InstallRunners); err != nil {
		return out, fmt.Errorf("tasks: workspace install runners: %w", err)
	}
	p.Limit = min(p.Limit, PageSize)
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[Runner]{
		Select:  runnerSelect,
		Args:    []any{cur.ID, onlineWindow.String(), admin},
		TimeCol: "r.created_at", IDCol: "r.id",
		Scan: func(rows pgx.Rows) (Runner, error) { return scanRunner(rows, cur, admin) },
		Key:  func(r Runner) (time.Time, string) { return r.CreatedAt, r.ID },
	})
	if err != nil {
		return out, fmt.Errorf("tasks: list runners: %w", err)
	}
	out.Items, out.NextCursor, out.InstallAdmin = page.Items, page.NextCursor, admin
	if out.Items == nil {
		out.Items = []Runner{}
	}
	return out, nil
}

// getRunner returns one runner the workspace sees.
func (s *Service) getRunner(ctx context.Context, cur workspaces.Current, installAdmin bool, id string) (Runner, error) {
	r, err := scanRunner(s.pool.QueryRow(ctx, runnerSelect+` AND r.id = $4`, cur.ID, onlineWindow.String(), installAdmin, id), cur, installAdmin)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, fmt.Errorf("tasks: get runner: %w", err)
	}
	return r, nil
}

// errLabels is a bad runner label list.
var errLabels = fieldError("labels", fmt.Sprintf("Use at most %d labels of lower-case letters, digits and hyphens.", plan.MaxLabels))

// normLabels sorts and deduplicates labels, checking each (contracts m4 §2).
func normLabels(labels []string) ([]string, error) {
	out := slices.Clone(labels)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > plan.MaxLabels {
		return nil, errLabels
	}
	for _, l := range out {
		if !plan.LabelRE.MatchString(l) {
			return nil, errLabels
		}
	}
	return out, nil
}

// RunnerInput is a POST /api/runners body.
type RunnerInput struct {
	Name   string
	Shared bool     // an install runner; install admins only
	Labels []string // checked by CreateRunner
}

// CreateRunner registers a runner and returns it with its token, which is
// stored only as a hash and cannot be shown again.
func (s *Service) CreateRunner(ctx context.Context, cur workspaces.Current, userID string, in RunnerInput) (Runner, string, error) {
	admin, err := s.isInstallAdmin(ctx, userID)
	if err != nil {
		return Runner{}, "", err
	}
	if !canEditRunner(cur, admin, in.Shared) {
		return Runner{}, "", ErrForbidden
	}
	labels, err := normLabels(in.Labels)
	if err != nil {
		return Runner{}, "", err
	}
	var workspaceID *string
	if !in.Shared {
		workspaceID = &cur.ID
	}
	token := runnerapi.TokenPrefix + authtoken.RandomHex(32)
	r := Runner{Name: in.Name, Shared: in.Shared, Labels: labels, Accepting: true, CanEdit: true}
	r.normalise()
	if r.ID, r.Instance, r.CreatedAt, err = insertRunner(ctx, s.pool, workspaceID, in.Name, token, &userID, labels); err != nil {
		return Runner{}, "", err
	}
	return r, token, nil
}

// RunnerPatch is a PATCH /api/runners/{id} body; nil fields stay.
type RunnerPatch struct {
	Name      *string
	Labels    *[]string // checked by UpdateRunner
	Accepting *bool
}

// loadRunnerForEdit locks a runner the workspace sees and checks the
// caller may edit it.
func (s *Service) loadRunnerForEdit(ctx context.Context, tx pgx.Tx, cur workspaces.Current, admin bool, id string) error {
	var shared bool
	err := tx.QueryRow(ctx,
		`SELECT workspace_id IS NULL FROM runners WHERE id = $1 AND (workspace_id = $2 OR workspace_id IS NULL) FOR UPDATE`,
		id, cur.ID).Scan(&shared)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load runner: %w", err)
	}
	if !canEditRunner(cur, admin, shared) {
		return ErrForbidden
	}
	return nil
}

// UpdateRunner renames a runner, sets its labels or stops and resumes its
// new claims (contracts m4 §5.2). It keeps its tasks either way.
func (s *Service) UpdateRunner(ctx context.Context, cur workspaces.Current, userID, id string, in RunnerPatch) (Runner, error) {
	admin, err := s.isInstallAdmin(ctx, userID)
	if err != nil {
		return Runner{}, err
	}
	var labels []string
	if in.Labels != nil {
		if labels, err = normLabels(*in.Labels); err != nil {
			return Runner{}, err
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Runner{}, fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := s.loadRunnerForEdit(ctx, tx, cur, admin, id); err != nil {
		return Runner{}, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE runners SET name = COALESCE($2, name), labels = COALESCE($3::text[], labels), accepting = COALESCE($4, accepting)
		 WHERE id = $1`, id, in.Name, labels, in.Accepting); err != nil {
		return Runner{}, fmt.Errorf("tasks: update runner: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Runner{}, fmt.Errorf("tasks: commit runner: %w", err)
	}
	return s.getRunner(ctx, cur, admin, id)
}

// DeleteRunner removes a runner that has no open tasks (of any workspace,
// for an install runner); its token stops working at once.
func (s *Service) DeleteRunner(ctx context.Context, cur workspaces.Current, userID, id string) error {
	admin, err := s.isInstallAdmin(ctx, userID)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// Locking the runner row waits out a poll that is claiming tasks for it.
	if err := s.loadRunnerForEdit(ctx, tx, cur, admin, id); err != nil {
		return err
	}
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM tasks WHERE runner_id = $1 AND state <> 'closed'`, id).Scan(&open); err != nil {
		return fmt.Errorf("tasks: count runner tasks: %w", err)
	}
	if open > 0 {
		return ErrOpenTasks
	}
	if _, err := tx.Exec(ctx, `DELETE FROM runners WHERE id = $1`, id); err != nil {
		return fmt.Errorf("tasks: delete runner: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit runner delete: %w", err)
	}
	return nil
}

// insertRunner adds a runner (workspaceID nil: an install runner;
// createdBy nil: made by `shiplog local-runner`) with a fresh instance, and
// returns its id, instance and creation time. The instance prefixes
// namespaces in a shared cluster; on the rare collision of 40 random bits it
// draws again (ON CONFLICT, so this also works inside a transaction).
func insertRunner(ctx context.Context, q querier, workspaceID *string, name, token string, createdBy *string, labels []string) (id, instance string, createdAt time.Time, err error) {
	for range 4 {
		instance = strings.ToLower(rand.Text()[:8])
		err = q.QueryRow(ctx,
			`INSERT INTO runners (workspace_id, name, instance, token_hash, created_by, labels)
			 VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (instance) DO NOTHING RETURNING id::text, created_at`,
			workspaceID, name, instance, authtoken.Hash(token), createdBy, labels).Scan(&id, &createdAt)
		if !errors.Is(err, pgx.ErrNoRows) {
			break
		}
	}
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("tasks: create runner: %w", err)
	}
	return id, instance, createdAt, nil
}

// EnsureLocalRunner gives the install runner the installer manages with
// `shiplog local-runner <name>` (contracts m7 §3.5) a new token: an install
// runner of that name that nobody created gets it in place of its old one,
// which stops working at once; without one, it is created (shared, no
// labels, no creator). It returns the token and the runner's instance.
func (s *Service) EnsureLocalRunner(ctx context.Context, name string) (token, instance string, err error) {
	if n := utf8.RuneCountInString(name); n < 1 || n > 100 || !utf8.ValidString(name) {
		return "", "", errors.New("tasks: a runner name is 1 to 100 characters")
	}
	token = runnerapi.TokenPrefix + authtoken.RandomHex(32)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", "", fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// Two installers at once must not create two runners of one name.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('shiplog.local-runner', 0))`); err != nil {
		return "", "", fmt.Errorf("tasks: lock local runner: %w", err)
	}
	err = tx.QueryRow(ctx,
		`UPDATE runners SET token_hash = $2
		 WHERE id = (SELECT id FROM runners WHERE workspace_id IS NULL AND created_by IS NULL AND name = $1
		             ORDER BY created_at, id LIMIT 1)
		 RETURNING instance`, name, authtoken.Hash(token)).Scan(&instance)
	if errors.Is(err, pgx.ErrNoRows) {
		_, instance, _, err = insertRunner(ctx, tx, nil, name, token, nil, []string{})
	}
	if err != nil {
		return "", "", fmt.Errorf("tasks: local runner: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", fmt.Errorf("tasks: commit local runner: %w", err)
	}
	return token, instance, nil
}

// caller is the runner a request authenticated as. WorkspaceID is "" for
// an install runner, which serves every workspace that allows it; runner
// routes check t.runner_id = caller and use the task's own workspace.
type caller struct {
	ID, WorkspaceID, Instance string
}

// authenticate finds the runner holding token; ErrNotFound when none.
func (s *Service) authenticate(ctx context.Context, token string) (caller, error) {
	var c caller
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, COALESCE(workspace_id::text, ''), instance FROM runners WHERE token_hash = $1`, authtoken.Hash(token),
	).Scan(&c.ID, &c.WorkspaceID, &c.Instance)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, fmt.Errorf("tasks: authenticate runner: %w", err)
	}
	return c, nil
}

// Limits on what a runner reports.
const (
	maxVersionLen = 100
	maxDetail     = 2000
	maxMessage    = 2000
	maxConfigBody = 64 << 10
)

// errBadReport is a runner request that breaks the protocol; the message
// tells the runner's author what.
type errBadReport struct{ msg string }

func (e errBadReport) Error() string { return e.msg }

func badReport(format string, args ...any) error { return errBadReport{fmt.Sprintf(format, args...)} }

// ErrBadClose means a runner reported closed for a task still wanted.
var ErrBadClose = errors.New("tasks: closed reported while desired is running")

// cacheOrEmpty gives a runner from before milestone 6, which sends no
// cache, an empty one.
func cacheOrEmpty(c runnerapi.CacheReport) runnerapi.CacheReport {
	if c.Images == nil {
		c.Images = []runnerapi.ProjectImage{}
	}
	if c.Pool == nil {
		c.Pool = []runnerapi.PoolWorkspace{}
	}
	return c
}

func validatePoll(req runnerapi.PollRequest) error {
	if len(req.RunnerVersion) > maxVersionLen {
		return badReport("runner_version is longer than %d characters", maxVersionLen)
	}
	if req.MaxTasks < 0 || req.MaxTasks > runnerapi.MaxRunnerTasks {
		return badReport("max_tasks must be between 0 and %d", runnerapi.MaxRunnerTasks)
	}
	if req.Since < 0 {
		return badReport("since must not be negative")
	}
	if err := runnerapi.CheckPreviewURL(req.PreviewURL); err != nil {
		return badReport("%s", err.Error())
	}
	if req.MaxMemoryMiB < 0 || req.MaxMemoryMiB > maxMemoryMiB || req.TaskMemoryMiB < 0 || req.TaskMemoryMiB > maxMemoryMiB {
		return badReport("max_memory_mib and task_memory_mib must be between 0 and %d", maxMemoryMiB)
	}
	if m := req.Servers.PostgresMajor; m != 0 && (m < 9 || m > 99) {
		return badReport("servers.postgres_major must be 0 or between 9 and 99")
	}
	if len(req.Servers.PostgresExtensions) > maxExtensions {
		return badReport("at most %d servers.postgres_extensions", maxExtensions)
	}
	for _, e := range req.Servers.PostgresExtensions {
		if !extensionRE.MatchString(e) {
			return badReport("servers.postgres_extensions: %q is not an extension name", e)
		}
	}
	if !runnerapi.ValidCacheReport(cacheOrEmpty(req.Cache)) {
		return badReport("cache: at most %d images and %d pool workspaces, each with a project id and a key or commit", runnerapi.MaxCacheItems, runnerapi.MaxCacheItems)
	}
	if !runnerapi.ValidChecks(req.Checks) {
		return badReport("checks: each status must be \"\", pending, ok, failed or skipped, with a detail of at most %d bytes of UTF-8", runnerapi.MaxCheckDetail)
	}
	if len(req.Leftovers) > runnerapi.MaxLeftovers {
		return badReport("at most %d leftovers", runnerapi.MaxLeftovers)
	}
	for _, l := range req.Leftovers {
		if !validResourceKind(l.Kind) {
			return badReport("leftover kind %q is not known", l.Kind)
		}
		if !validResourceName(l.Name) {
			return badReport("a leftover name must be 1 to %d characters of valid UTF-8", maxResourceName)
		}
		if l.TaskID != "" && !users.ValidUUID(l.TaskID) {
			return badReport("leftover task_id must be empty or a task id")
		}
	}
	return nil
}

// Bounds of what a runner reports in milestone 3.
const (
	maxMemoryMiB    = 16777216 // the tasks table's memory_mib check
	maxExtensions   = 200
	maxResourceName = 200
	maxReason       = 300
)

var extensionRE = regexp.MustCompile(`^[a-z0-9_]{1,63}$`)

func validResourceKind(k string) bool {
	switch k {
	case runnerapi.ResourceNamespace, runnerapi.ResourceDatabase, runnerapi.ResourceBucket, runnerapi.ResourceLogin:
		return true
	}
	return false
}

func validResourceName(n string) bool {
	return n != "" && utf8.ValidString(n) && utf8.RuneCountInString(n) <= maxResourceName
}

// Long-poll timing; variables so tests need not wait 25 seconds.
var (
	pollWait  = runnerapi.PollWait
	pollEvery = time.Second
)

// Poll records the runner's report, claims queued tasks up to its capacity
// and returns all its open tasks, waiting up to pollWait for a change when
// there is none newer than req.Since. Since 0 is a runner's first poll (it
// has seen nothing yet) and is answered at once; after it a runner sends at
// least 1, the smallest generation. Work queued while the poll waits is
// claimed and wakes it.
func (s *Service) Poll(ctx context.Context, c caller, req runnerapi.PollRequest) (runnerapi.PollResponse, error) {
	claimed, err := s.claim(ctx, c, req)
	if err != nil {
		return runnerapi.PollResponse{}, err
	}
	deadline := time.NewTimer(pollWait)
	defer deadline.Stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	answer := func(resp runnerapi.PollResponse) (runnerapi.PollResponse, error) {
		var err error
		if resp.Pool, err = s.poolTargets(context.WithoutCancel(ctx), c); err != nil {
			return runnerapi.PollResponse{}, err
		}
		return resp, nil
	}
	for {
		tasks, newest, err := s.runnerTasks(ctx, c.ID)
		if err != nil {
			return runnerapi.PollResponse{}, err
		}
		resp := runnerapi.PollResponse{Instance: c.Instance, Tasks: tasks}
		if claimed > 0 || req.Since == 0 || newest > req.Since {
			return answer(resp)
		}
		select {
		case <-ctx.Done():
			return answer(resp)
		case <-s.stopPolls:
			return answer(resp)
		case <-deadline.C:
			return answer(resp)
		case <-tick.C:
		}
		if len(tasks) < req.MaxTasks {
			if claimed, err = s.claimQueued(ctx, c, req); err != nil {
				return runnerapi.PollResponse{}, err
			}
		}
	}
}

// claimWorkspaces is "task t's workspace may be served by the runner whose
// workspace is param": that workspace, or for an install runner (param
// NULL) any workspace that allows install runners. Needs workspaces w
// joined on t.
func claimWorkspaces(param string) string {
	return `(t.workspace_id = ` + param + `::uuid OR (` + param + `::uuid IS NULL AND w.install_runners))`
}

// claimQueued claims only when a workspace the runner serves has queued
// work and the runner takes new tasks, so a waiting poll costs one read a
// second.
func (s *Service) claimQueued(ctx context.Context, c caller, req runnerapi.PollRequest) (int, error) {
	var queued bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM tasks t JOIN workspaces w ON w.id = t.workspace_id
		                WHERE `+claimWorkspaces("$2")+` AND t.runner_id IS NULL AND t.state = 'queued' AND t.desired = 'running'
		                  AND `+claimable+`)
		    AND EXISTS (SELECT 1 FROM runners WHERE id = $1 AND accepting)`,
		c.ID, nilIfEmpty(c.WorkspaceID)).Scan(&queued); err != nil {
		return 0, fmt.Errorf("tasks: queued check: %w", err)
	}
	if !queued {
		return 0, nil
	}
	return s.claim(ctx, c, req)
}

// claim updates the runner's row and assigns it queued tasks in fair turns
// (contracts m3 §5.5, m4 §5.3), in one transaction. It returns how many
// tasks it claimed, shared backends included.
func (s *Service) claim(ctx context.Context, c caller, req runnerapi.PollRequest) (int, error) {
	exts := slices.Clone(req.Servers.PostgresExtensions)
	if exts == nil {
		exts = []string{}
	}
	slices.Sort(exts) // plan.Data searches them
	servers := runnerapi.Servers{PostgresMajor: req.Servers.PostgresMajor, PostgresExtensions: exts, MinIO: req.Servers.MinIO}
	leftovers := req.Leftovers
	if leftovers == nil {
		leftovers = []runnerapi.Leftover{}
	}
	cache := cacheOrEmpty(req.Cache)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("tasks: begin poll: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// The row lock serialises polls of one runner. Labels and accepting
	// are the dashboard's; the poll only reads them.
	var accepting bool
	var labels []string
	if err := tx.QueryRow(ctx,
		`UPDATE runners SET last_seen_at = now(), version = $2, preview_url = $3, max_tasks = $4,
		        max_memory_mib = $5, task_memory_mib = $6, servers = $7, leftovers = $8, cache = $9, checks = $10
		 WHERE id = $1 RETURNING accepting, labels`,
		c.ID, req.RunnerVersion, req.PreviewURL, req.MaxTasks, req.MaxMemoryMiB, req.TaskMemoryMiB, servers, leftovers, cache, req.Checks,
	).Scan(&accepting, &labels); err != nil {
		return 0, fmt.Errorf("tasks: runner seen: %w", err)
	}
	// No two claims pass a workspace or person limit together, whichever
	// runners make them: a workspace's own runner and an install runner
	// can both take its tasks.
	//
	// ponytail: one lock for all claims of the install; the ceiling is
	// claim throughput across workspaces. Upgrade: per-workspace locks
	// taken in id order.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('shiplog.claim', 0))`); err != nil {
		return 0, fmt.Errorf("tasks: lock claims: %w", err)
	}
	if labels == nil {
		labels = []string{}
	}
	claimed := 0
	for range runnerapi.MaxRunnerTasks {
		if !accepting {
			break
		}
		var taskID string
		var backendID *string
		err := tx.QueryRow(ctx, claimPick,
			c.ID, nilIfEmpty(c.WorkspaceID), req.MaxTasks, req.MaxMemoryMiB, req.TaskMemoryMiB, labels).Scan(&taskID, &backendID)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("tasks: pick task: %w", err)
		}
		if backendID != nil {
			if _, err := tx.Exec(ctx,
				`UPDATE tasks SET runner_id = $1, updated_at = now() WHERE id = $2 AND runner_id IS NULL`, c.ID, *backendID); err != nil {
				return 0, fmt.Errorf("tasks: claim backend: %w", err)
			}
			claimed++
		}
		if _, err := tx.Exec(ctx, `UPDATE tasks SET runner_id = $1, updated_at = now() WHERE id = $2`, c.ID, taskID); err != nil {
			return 0, fmt.Errorf("tasks: claim: %w", err)
		}
		claimed++
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks t SET state = 'closed', closed_at = now(), updated_at = now()
		 FROM workspaces w
		 WHERE w.id = t.workspace_id AND `+claimWorkspaces("$1")+`
		   AND t.desired = 'deleted' AND t.runner_id IS NULL AND t.state <> 'closed'`,
		nilIfEmpty(c.WorkspaceID)); err != nil {
		return 0, fmt.Errorf("tasks: close unclaimed: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("tasks: commit poll: %w", err)
	}
	return claimed, nil
}

// claimPick is one round of the fair claim: the queued task that fits the
// runner ($1: id, $3: max_tasks, $4: max_memory_mib, $5: task_memory_mib;
// 0 = no memory limit; $6: its labels, all of the task's labels among them)
// and its own workspace's and person's limits, from the workspaces the
// runner serves ($2, NULL for an install runner); of the workspace with the
// least memory in use, then the person with the least, oldest first; with
// the id of its shared backend when that is not claimed yet and comes
// along. A UI-only task whose backend another runner holds is never picked.
const claimPick = `
WITH rn AS (SELECT count(*) AS n, COALESCE(sum(memory_mib), 0) AS mem FROM tasks WHERE runner_id = $1 AND state <> 'closed')
SELECT t.id::text, CASE WHEN b.runner_id IS NULL THEN b.id::text END
FROM tasks t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN tasks b ON b.id = t.backend_task_id
LEFT JOIN task_limits wl ON wl.workspace_id = t.workspace_id AND wl.user_id IS NULL
LEFT JOIN task_limits pl ON pl.workspace_id = t.workspace_id AND pl.user_id = t.created_by
CROSS JOIN LATERAL (SELECT count(*) AS n, COALESCE(sum(memory_mib), 0) AS mem FROM tasks x
                    WHERE x.workspace_id = t.workspace_id AND x.runner_id IS NOT NULL AND x.state <> 'closed') ws
CROSS JOIN LATERAL (SELECT count(*) AS n, COALESCE(sum(memory_mib), 0) AS mem FROM tasks p
                    WHERE p.workspace_id = t.workspace_id AND p.created_by = t.created_by AND p.runner_id IS NOT NULL AND p.state <> 'closed') pu
CROSS JOIN LATERAL (SELECT CASE WHEN b.id IS NOT NULL AND b.runner_id IS NULL THEN 1 ELSE 0 END AS n,
                           CASE WHEN b.id IS NOT NULL AND b.runner_id IS NULL THEN b.memory_mib ELSE 0 END AS mem) nb
CROSS JOIN rn
WHERE (t.workspace_id = $2::uuid OR ($2::uuid IS NULL AND w.install_runners))
  AND t.kind IN ('task', 'pr') AND t.runner_id IS NULL AND t.state = 'queued' AND t.desired = 'running'
  AND ` + claimable + `
  AND to_jsonb($6::text[]) @> COALESCE(t.settings->'labels', '[]'::jsonb)
  AND ($5 = 0 OR (t.memory_mib <= $5 AND nb.mem <= $5))
  AND (t.backend_task_id IS NULL OR (b.runner_id IS NULL AND b.state <> 'closed') OR b.runner_id = $1)
  AND rn.n + 1 + nb.n <= $3
  AND ($4 = 0 OR rn.mem + t.memory_mib + nb.mem <= $4)
  AND (wl.max_running IS NULL OR ws.n + 1 + nb.n <= wl.max_running)
  AND (wl.max_memory_mib IS NULL OR ws.mem + t.memory_mib + nb.mem <= wl.max_memory_mib)
  AND (pl.max_running IS NULL OR pu.n + 1 <= pl.max_running)
  AND (pl.max_memory_mib IS NULL OR pu.mem + t.memory_mib <= pl.max_memory_mib)
ORDER BY ws.mem, pu.mem, t.created_at, t.id
LIMIT 1
FOR UPDATE OF t SKIP LOCKED`

// claimable is "queued task t may be claimed": a fork PR preview only at a
// commit an owner or admin approved (contracts m5 §3.3).
const claimable = `(NOT t.pr_fork OR t.pr_approved_sha = t.commit_sha)`

// runnerTasks returns the runner's open tasks and their largest generation.
//
// ponytail: approved_configs lists every approved hash of the project; fine
// for the handful a project collects, cap or prune it if one gathers hundreds.
func (s *Service) runnerTasks(ctx context.Context, runnerID string) ([]runnerapi.Task, int64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT t.id::text, t.number, t.generation, t.desired, t.state, t.repo, t.ref, t.commit_sha,
		        COALESCE(t.project_id::text, ''),
		        COALESCE((SELECT r.default_branch FROM repos r
		                  WHERE r.project_id = t.project_id AND lower(r.full_name) = t.repo LIMIT 1), ''),
		        t.preview_host, t.preview_key_enc,
		        COALESCE((SELECT array_agg(c.sha256 ORDER BY c.sha256) FROM preview_configs c
		                  WHERE c.project_id = t.project_id AND c.approved_at IS NOT NULL), '{}'),
		        t.kind, t.settings, COALESCE(t.backend_task_id::text, ''), t.pr_fork, tp.id, tp.status, tp.branch, t.pushed_sha = '',
		        t.namespace,
		        t.state = 'failed' AND t.ready_at IS NULL AND t.kind <> 'backend'
		          AND NOT EXISTS (SELECT 1 FROM task_messages m WHERE m.task_id = t.id AND m.status <> 'queued')
		 FROM tasks t
		 LEFT JOIN task_pushes tp ON tp.task_id = t.id AND tp.status IN ('queued', 'running') AND t.desired = 'running'
		 WHERE t.runner_id = $1 AND t.state <> 'closed' ORDER BY t.created_at, t.id`, runnerID)
	if err != nil {
		return nil, 0, fmt.Errorf("tasks: runner tasks: %w", err)
	}
	var newest int64
	out := []runnerapi.Task{}
	type row struct {
		t                      runnerapi.Task
		enc                    string
		pushID                 *int64
		pushStatus, pushBranch *string
		newBranch              bool
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		if err := r.Scan(&x.t.ID, &x.t.Number, &x.t.Generation, &x.t.Desired, &x.t.State, &x.t.Repo, &x.t.Ref, &x.t.Commit,
			&x.t.Project, &x.t.BaseBranch, &x.t.PreviewHost, &x.enc, &x.t.ApprovedConfigs,
			&x.t.Kind, &x.t.Settings, &x.t.BackendID, &x.t.Fork, &x.pushID, &x.pushStatus, &x.pushBranch, &x.newBranch,
			&x.t.Namespace, &x.t.Release); err != nil {
			return x, err
		}
		if x.pushID != nil {
			x.t.Push = &runnerapi.PushRequest{ID: *x.pushID, Status: *x.pushStatus, Branch: *x.pushBranch, BaseCommit: x.t.Commit, NewBranch: x.newBranch}
		}
		return x, nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("tasks: scan runner tasks: %w", err)
	}
	for _, x := range list {
		key, err := s.previewKey(x.enc)
		if err != nil {
			return nil, 0, err
		}
		x.t.PreviewKey = base64.StdEncoding.EncodeToString(key)
		x.t.Settings.Normalize()
		newest = max(newest, x.t.Generation)
		out = append(out, x.t)
	}
	if err := s.fillAgents(ctx, runnerID, out); err != nil {
		return nil, 0, err
	}
	return out, newest, nil
}

// cutBytes cuts s to at most n bytes on a character boundary: at most n
// characters whatever the database's encoding counts.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func validateReport(rep *runnerapi.StateReport) error {
	if !runnerapi.ValidRunnerState(rep.State) {
		return badReport("state %q is not one a runner may report", rep.State)
	}
	if len(rep.Events) > runnerapi.MaxEvents {
		return badReport("at most %d events per report", runnerapi.MaxEvents)
	}
	for i := range rep.Events {
		switch rep.Events[i].Level {
		case "info", "warn", "error":
		default:
			return badReport("event level %q must be info, warn or error", rep.Events[i].Level)
		}
		rep.Events[i].Message = cutBytes(strings.ToValidUTF8(rep.Events[i].Message, "?"), maxMessage)
	}
	rep.Detail = cutBytes(strings.ToValidUTF8(rep.Detail, "?"), maxDetail)
	if len(rep.Choices) > runnerapi.MaxChoices {
		return badReport("at most %d choices", runnerapi.MaxChoices)
	}
	for _, ch := range rep.Choices {
		switch ch.Service {
		case runnerapi.ChoicePostgres, runnerapi.ChoiceRedis, runnerapi.ChoiceMinIO, runnerapi.ChoiceBackend:
		default:
			return badReport("choice service %q is not known", ch.Service)
		}
		switch ch.Mode {
		case runnerapi.ModeShared, runnerapi.ModeContainer, runnerapi.ModeOwn, runnerapi.ModeBackend:
		default:
			return badReport("choice mode %q is not known", ch.Mode)
		}
		if ch.Reason == "" || !utf8.ValidString(ch.Reason) || strings.ContainsRune(ch.Reason, 0) || utf8.RuneCountInString(ch.Reason) > maxReason {
			return badReport("a choice reason must be 1 to %d characters of text", maxReason)
		}
	}
	if rep.Namespace != "" && !runnerapi.ValidNamespace(rep.Namespace) {
		return badReport("namespace %q is not a namespace name", cutBytes(rep.Namespace, 100))
	}
	if rep.DiskUsedMiB != nil && *rep.DiskUsedMiB < 0 {
		return badReport("disk_used_mib must not be negative")
	}
	if cfg := rep.Config; cfg != nil {
		if len(cfg.Body) > maxConfigBody {
			return badReport("config body is larger than %d bytes", maxConfigBody)
		}
		sum := sha256.Sum256([]byte(cfg.Body))
		if cfg.SHA256 != hex.EncodeToString(sum[:]) {
			return badReport("config sha256 does not match its body")
		}
	}
	return nil
}

// Report applies a runner's state report for one of its tasks.
func (s *Service) Report(ctx context.Context, c caller, taskID string, rep runnerapi.StateReport) error {
	if err := validateReport(&rep); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin report: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if rep.ReleasedGen != 0 && rep.State != runnerapi.StateFailed {
		return badReport("only a failed task is released")
	}
	var state, desired, namespace string
	var projectID *string
	var hasPR bool
	err = tx.QueryRow(ctx,
		`SELECT state, desired, project_id::text, pr_number IS NOT NULL, namespace FROM tasks WHERE id = $1 AND runner_id = $2 FOR UPDATE`,
		taskID, c.ID).Scan(&state, &desired, &projectID, &hasPR, &namespace)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load for report: %w", err)
	}
	if state == runnerapi.StateClosed {
		return nil
	}
	if rep.State == runnerapi.StateClosed && desired != runnerapi.DesiredDeleted {
		return ErrBadClose
	}
	// A pass that began before the delete may still report progress; the
	// task only moves towards closed from here.
	if desired == runnerapi.DesiredDeleted && rep.State != runnerapi.StateDeleting && rep.State != runnerapi.StateClosed {
		return nil
	}
	// A namespace is adopted once, before the task starts (contracts m6
	// §5.3), so a restarted runner finds the task where it put it.
	if rep.Namespace != "" {
		switch state {
		case runnerapi.StateQueued, runnerapi.StatePreparing, runnerapi.StateNeedsApproval:
		default:
			return badReport("a namespace is reported only before the task starts")
		}
		if namespace != "" && namespace != rep.Namespace {
			return badReport("the task already has the namespace %s", namespace)
		}
	}
	cfgSHA := ""
	// A task whose project was deleted has nowhere to keep its config; it can
	// only be deleted, which needs no approval.
	if rep.Config != nil && projectID != nil {
		cfgSHA = rep.Config.SHA256
		if _, err := tx.Exec(ctx,
			`INSERT INTO preview_configs (project_id, sha256, body) VALUES ($1, $2, $3)
			 ON CONFLICT (project_id, sha256) DO UPDATE SET seen_at = now()`,
			*projectID, cfgSHA, rep.Config.Body); err != nil {
			return fmt.Errorf("tasks: save config: %w", err)
		}
	}
	// nil choices or disk: unchanged.
	var choices, disk any
	if rep.Choices != nil {
		choices = rep.Choices
	}
	if rep.DiskUsedMiB != nil {
		disk = *rep.DiskUsedMiB
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET state = $2, detail = $3, updated_at = now(),
		        config_sha256 = CASE WHEN $4 = '' THEN config_sha256 ELSE $4 END,
		        closed_at = CASE WHEN $2 = 'closed' THEN now() ELSE closed_at END,
		        choices = COALESCE($5::jsonb, choices), disk_used_mib = COALESCE($6::int, disk_used_mib),
		        asleep_since = CASE WHEN $2 = 'asleep' THEN COALESCE(asleep_since, now()) END,
		        namespace = CASE WHEN $7 = '' THEN namespace ELSE $7 END,
		        ready_at = CASE WHEN $2 = 'ready' THEN COALESCE(ready_at, now()) ELSE ready_at END
		 WHERE id = $1`, taskID, rep.State, rep.Detail, cfgSHA, choices, disk, rep.Namespace); err != nil {
		return fmt.Errorf("tasks: update state: %w", err)
	}
	if rep.ReleasedGen != 0 && state == runnerapi.StateFailed {
		if _, err := tx.Exec(ctx,
			`UPDATE tasks SET runner_id = NULL, namespace = '',
			        detail = CASE WHEN generation > $2 THEN '' ELSE detail END,
			        state = CASE WHEN generation > $2 THEN 'queued' ELSE state END
			 WHERE id = $1 AND ready_at IS NULL`, taskID, rep.ReleasedGen); err != nil {
			return fmt.Errorf("tasks: release: %w", err)
		}
	}
	// Sleeping and waking keep the link working: the comment stays "live".
	wake := state == runnerapi.StateAsleep && rep.State == runnerapi.StateReady
	if hasPR && rep.State != state && commentStates[rep.State] && !wake {
		if err := enqueueComment(ctx, tx, taskID); err != nil {
			return err
		}
	}
	if len(rep.Events) > 0 {
		at := make([]time.Time, len(rep.Events))
		levels := make([]string, len(rep.Events))
		msgs := make([]string, len(rep.Events))
		now := time.Now()
		for i, e := range rep.Events {
			at[i], levels[i], msgs[i] = e.At, e.Level, e.Message
			if e.At.IsZero() {
				at[i] = now
			}
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO task_events (task_id, at, level, message)
			 SELECT $1, a, l, m FROM unnest($2::timestamptz[], $3::text[], $4::text[]) WITH ORDINALITY AS e(a, l, m, n) ORDER BY n`,
			taskID, at, levels, msgs); err != nil {
			return fmt.Errorf("tasks: save events: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit report: %w", err)
	}
	return nil
}

// MaxArchive caps a code download; a larger stream is cut and the runner
// fails the task.
const MaxArchive = 500 << 20

// archiveTimeout bounds one code download.
const archiveTimeout = 30 * time.Minute

// Code opens the GitHub archive of the runner's task at its commit. The
// GitHub token never leaves the API.
func (s *Service) Code(ctx context.Context, c caller, taskID string) (io.ReadCloser, error) {
	var workspaceID, repo, commit string
	var createdBy *string
	// A shared backend has no creator; it reads the repo as the creator of
	// its oldest open user, which also works in user-token mode (no App
	// installation), where Create read the commit with that user's token.
	err := s.pool.QueryRow(ctx,
		`SELECT t.workspace_id::text, t.repo, t.commit_sha, COALESCE(t.created_by,
		   (SELECT u.created_by FROM tasks u WHERE u.backend_task_id = t.id AND u.state <> 'closed'
		      AND u.desired = 'running' AND u.created_by IS NOT NULL ORDER BY u.created_at LIMIT 1))::text
		 FROM tasks t WHERE t.id = $1 AND t.runner_id = $2 AND t.state <> 'closed'`, taskID, c.ID,
	).Scan(&workspaceID, &repo, &commit, &createdBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("tasks: load for code: %w", err)
	}
	userID := ""
	if createdBy != nil {
		userID = *createdBy
	}
	gh, err := s.ws.GitHub(ctx, workspaceID, userID)
	if err != nil {
		return nil, fmt.Errorf("tasks: github client: %w", err)
	}
	return gh.Archive(ctx, repo, commit)
}

// SetupRunner is what the Getting started checks (contracts m7 §3.6) read
// of a runner.
type SetupRunner struct {
	Online       bool // polled within onlineWindow
	Accepting    bool
	MaxMemoryMiB int // 0: no limit
	Checks       runnerapi.Checks
}

// BestRunner returns the runner the workspace's checks look at, of those
// that may take its tasks (its own, and install runners when it allows
// them): online and accepting first, then with network blocking ok, then
// with the most free memory. ok is false when there is none.
func (s *Service) BestRunner(ctx context.Context, workspaceID string) (r SetupRunner, ok bool, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT COALESCE(r.last_seen_at > now() - $2::interval, false), r.accepting, r.max_memory_mib, r.checks
		 FROM runners r
		 JOIN workspaces w ON w.id = $1
		 CROSS JOIN LATERAL (SELECT COALESCE(sum(t.memory_mib), 0) AS mem FROM tasks t
		                     WHERE t.runner_id = r.id AND t.state <> 'closed') u
		 WHERE r.workspace_id = $1 OR (r.workspace_id IS NULL AND w.install_runners)
		 ORDER BY COALESCE(r.last_seen_at > now() - $2::interval AND r.accepting, false) DESC,
		          COALESCE(r.checks->'isolation'->>'status', '') = 'ok' DESC,
		          CASE WHEN r.max_memory_mib = 0 THEN $3 ELSE r.max_memory_mib - u.mem END DESC,
		          r.created_at, r.id
		 LIMIT 1`, workspaceID, onlineWindow.String(), maxMemoryMiB,
	).Scan(&r.Online, &r.Accepting, &r.MaxMemoryMiB, &r.Checks)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("tasks: best runner: %w", err)
	}
	return r, true, nil
}
