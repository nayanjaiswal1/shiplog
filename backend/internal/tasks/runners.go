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
	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/kit/pagination"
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
}

// normalise makes the runner's lists [] instead of null.
func (r *Runner) normalise() {
	if r.Servers.PostgresExtensions == nil {
		r.Servers.PostgresExtensions = []string{}
	}
	if r.Leftovers == nil {
		r.Leftovers = []runnerapi.Leftover{}
	}
}

// ListRunners returns one page of the workspace's runners, newest first.
func (s *Service) ListRunners(ctx context.Context, workspaceID string, p pagination.Params) (pagination.Page[Runner], error) {
	p.Limit = min(p.Limit, PageSize)
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[Runner]{
		Select: `SELECT r.id::text, r.name, r.instance, COALESCE(r.last_seen_at > now() - $2::interval, false),
		                r.version, r.last_seen_at, r.max_tasks, u.n, r.created_at,
		                r.max_memory_mib, r.task_memory_mib, u.mem, r.servers, r.leftovers
		         FROM runners r
		         CROSS JOIN LATERAL (SELECT count(*) AS n, COALESCE(sum(t.memory_mib), 0) AS mem
		                             FROM tasks t WHERE t.runner_id = r.id AND t.state <> 'closed') u
		         WHERE r.workspace_id = $1`,
		Args:    []any{workspaceID, onlineWindow.String()},
		TimeCol: "r.created_at", IDCol: "r.id",
		Scan: func(rows pgx.Rows) (Runner, error) {
			var r Runner
			err := rows.Scan(&r.ID, &r.Name, &r.Instance, &r.Online, &r.Version, &r.LastSeenAt, &r.MaxTasks, &r.OpenTasks, &r.CreatedAt,
				&r.MaxMemoryMiB, &r.TaskMemoryMiB, &r.MemoryInUseMiB, &r.Servers, &r.Leftovers)
			r.normalise()
			return r, err
		},
		Key: func(r Runner) (time.Time, string) { return r.CreatedAt, r.ID },
	})
	if err != nil {
		return page, fmt.Errorf("tasks: list runners: %w", err)
	}
	return page, nil
}

// CreateRunner registers a runner and returns it with its token, which is
// stored only as a hash and cannot be shown again.
func (s *Service) CreateRunner(ctx context.Context, cur workspaces.Current, userID, name string) (Runner, string, error) {
	if !cur.CanManage() {
		return Runner{}, "", ErrForbidden
	}
	token := runnerapi.TokenPrefix + authtoken.RandomHex(32)
	// The instance prefixes namespaces in a shared cluster; on the rare
	// collision of 40 random bits, draw again.
	for attempt := 0; ; attempt++ {
		r := Runner{Name: name, Instance: strings.ToLower(rand.Text()[:8])}
		r.normalise()
		err := s.pool.QueryRow(ctx,
			`INSERT INTO runners (workspace_id, name, instance, token_hash, created_by)
			 VALUES ($1, $2, $3, $4, $5) RETURNING id::text, created_at`,
			cur.ID, name, r.Instance, authtoken.Hash(token), userID).Scan(&r.ID, &r.CreatedAt)
		if db.IsUniqueViolation(err) && attempt < 3 {
			continue
		}
		if err != nil {
			return Runner{}, "", fmt.Errorf("tasks: create runner: %w", err)
		}
		return r, token, nil
	}
}

// DeleteRunner removes a runner that has no open tasks; its token stops
// working at once.
func (s *Service) DeleteRunner(ctx context.Context, cur workspaces.Current, id string) error {
	if !cur.CanManage() {
		return ErrForbidden
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// Locking the runner row waits out a poll that is claiming tasks for it.
	var open int
	err = tx.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM tasks t WHERE t.runner_id = r.id AND t.state <> 'closed')
		 FROM runners r WHERE r.id = $1 AND r.workspace_id = $2 FOR UPDATE`, id, cur.ID).Scan(&open)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load runner: %w", err)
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

// caller is the runner a request authenticated as.
type caller struct {
	ID, WorkspaceID, Instance string
}

// authenticate finds the runner holding token; ErrNotFound when none.
func (s *Service) authenticate(ctx context.Context, token string) (caller, error) {
	var c caller
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, workspace_id::text, instance FROM runners WHERE token_hash = $1`, authtoken.Hash(token),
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
	for {
		tasks, newest, err := s.runnerTasks(ctx, c.ID)
		if err != nil {
			return runnerapi.PollResponse{}, err
		}
		resp := runnerapi.PollResponse{Instance: c.Instance, Tasks: tasks}
		if claimed > 0 || req.Since == 0 || newest > req.Since {
			return resp, nil
		}
		select {
		case <-ctx.Done():
			return resp, nil
		case <-s.stopPolls:
			return resp, nil
		case <-deadline.C:
			return resp, nil
		case <-tick.C:
		}
		if len(tasks) < req.MaxTasks {
			if claimed, err = s.claimQueued(ctx, c, req); err != nil {
				return runnerapi.PollResponse{}, err
			}
		}
	}
}

// claimQueued claims only when the workspace has queued work, so a waiting
// poll costs one read a second.
func (s *Service) claimQueued(ctx context.Context, c caller, req runnerapi.PollRequest) (int, error) {
	var queued bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM tasks WHERE workspace_id = $1 AND runner_id IS NULL AND state = 'queued' AND desired = 'running')`,
		c.WorkspaceID).Scan(&queued); err != nil {
		return 0, fmt.Errorf("tasks: queued check: %w", err)
	}
	if !queued {
		return 0, nil
	}
	return s.claim(ctx, c, req)
}

// claim updates the runner's row and assigns it queued tasks in fair turns
// (contracts m3 §5.5), in one transaction. It returns how many tasks it
// claimed, shared backends included.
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
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("tasks: begin poll: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// The row lock serialises polls of one runner.
	if _, err := tx.Exec(ctx,
		`UPDATE runners SET last_seen_at = now(), version = $2, preview_url = $3, max_tasks = $4,
		        max_memory_mib = $5, task_memory_mib = $6, servers = $7, leftovers = $8
		 WHERE id = $1`,
		c.ID, req.RunnerVersion, req.PreviewURL, req.MaxTasks, req.MaxMemoryMiB, req.TaskMemoryMiB, servers, leftovers); err != nil {
		return 0, fmt.Errorf("tasks: runner seen: %w", err)
	}
	// Two runners of one workspace cannot both pass a workspace or person
	// limit: their claims take turns.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('shiplog.claim:' || $1, 0))`, c.WorkspaceID); err != nil {
		return 0, fmt.Errorf("tasks: lock claims: %w", err)
	}
	claimed := 0
	for range runnerapi.MaxRunnerTasks {
		var taskID string
		var backendID *string
		err := tx.QueryRow(ctx, claimPick,
			c.ID, c.WorkspaceID, req.MaxTasks, req.MaxMemoryMiB, req.TaskMemoryMiB).Scan(&taskID, &backendID)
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
		`UPDATE tasks SET state = 'closed', closed_at = now(), updated_at = now()
		 WHERE workspace_id = $1 AND desired = 'deleted' AND runner_id IS NULL AND state <> 'closed'`,
		c.WorkspaceID); err != nil {
		return 0, fmt.Errorf("tasks: close unclaimed: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("tasks: commit poll: %w", err)
	}
	return claimed, nil
}

// claimPick is one round of the fair claim: the queued task that fits the
// runner ($1: id, $3: max_tasks, $4: max_memory_mib, $5: task_memory_mib;
// 0 = no memory limit) and the workspace's ($2) and its person's limits,
// of the person with the least memory in use, oldest first; with the id of
// its shared backend when that is not claimed yet and comes along. A UI-only
// task whose backend another runner holds is never picked. A runner serves
// one workspace, so the workspace's memory in use (first in the order of
// design §16.1) is the same for every candidate and left out.
const claimPick = `
WITH rn AS (SELECT count(*) AS n, COALESCE(sum(memory_mib), 0) AS mem FROM tasks WHERE runner_id = $1 AND state <> 'closed'),
     ws AS (SELECT count(*) AS n, COALESCE(sum(memory_mib), 0) AS mem FROM tasks
            WHERE workspace_id = $2 AND runner_id IS NOT NULL AND state <> 'closed'),
     wl AS (SELECT max_running, max_memory_mib FROM task_limits WHERE workspace_id = $2 AND user_id IS NULL)
SELECT t.id::text, CASE WHEN b.runner_id IS NULL THEN b.id::text END
FROM tasks t
LEFT JOIN tasks b ON b.id = t.backend_task_id
LEFT JOIN task_limits pl ON pl.workspace_id = $2 AND pl.user_id = t.created_by
CROSS JOIN LATERAL (SELECT count(*) AS n, COALESCE(sum(memory_mib), 0) AS mem FROM tasks p
                    WHERE p.workspace_id = $2 AND p.created_by = t.created_by AND p.runner_id IS NOT NULL AND p.state <> 'closed') pu
CROSS JOIN LATERAL (SELECT CASE WHEN b.id IS NOT NULL AND b.runner_id IS NULL THEN 1 ELSE 0 END AS n,
                           CASE WHEN b.id IS NOT NULL AND b.runner_id IS NULL THEN b.memory_mib ELSE 0 END AS mem) nb
CROSS JOIN rn CROSS JOIN ws
LEFT JOIN wl ON true
WHERE t.workspace_id = $2 AND t.kind = 'task' AND t.runner_id IS NULL AND t.state = 'queued' AND t.desired = 'running'
  AND ($5 = 0 OR (t.memory_mib <= $5 AND nb.mem <= $5))
  AND (t.backend_task_id IS NULL OR (b.runner_id IS NULL AND b.state <> 'closed') OR b.runner_id = $1)
  AND rn.n + 1 + nb.n <= $3
  AND ($4 = 0 OR rn.mem + t.memory_mib + nb.mem <= $4)
  AND (wl.max_running IS NULL OR ws.n + 1 + nb.n <= wl.max_running)
  AND (wl.max_memory_mib IS NULL OR ws.mem + t.memory_mib + nb.mem <= wl.max_memory_mib)
  AND (pl.max_running IS NULL OR pu.n + 1 <= pl.max_running)
  AND (pl.max_memory_mib IS NULL OR pu.mem + t.memory_mib <= pl.max_memory_mib)
ORDER BY pu.mem, t.created_at, t.id
LIMIT 1
FOR UPDATE OF t SKIP LOCKED`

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
		        t.kind, t.settings, COALESCE(t.backend_task_id::text, '')
		 FROM tasks t WHERE t.runner_id = $1 AND t.state <> 'closed' ORDER BY t.created_at, t.id`, runnerID)
	if err != nil {
		return nil, 0, fmt.Errorf("tasks: runner tasks: %w", err)
	}
	var newest int64
	out := []runnerapi.Task{}
	type row struct {
		t   runnerapi.Task
		enc string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.t.ID, &x.t.Number, &x.t.Generation, &x.t.Desired, &x.t.State, &x.t.Repo, &x.t.Ref, &x.t.Commit,
			&x.t.Project, &x.t.BaseBranch, &x.t.PreviewHost, &x.enc, &x.t.ApprovedConfigs,
			&x.t.Kind, &x.t.Settings, &x.t.BackendID)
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
	var state, desired string
	var projectID *string
	err = tx.QueryRow(ctx,
		`SELECT state, desired, project_id::text FROM tasks WHERE id = $1 AND runner_id = $2 FOR UPDATE`,
		taskID, c.ID).Scan(&state, &desired, &projectID)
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
		        choices = COALESCE($5::jsonb, choices), disk_used_mib = COALESCE($6::int, disk_used_mib)
		 WHERE id = $1`, taskID, rep.State, rep.Detail, cfgSHA, choices, disk); err != nil {
		return fmt.Errorf("tasks: update state: %w", err)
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
