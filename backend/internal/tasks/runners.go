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
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/authtoken"
	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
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
}

// ListRunners returns one page of the workspace's runners, newest first.
func (s *Service) ListRunners(ctx context.Context, workspaceID string, p pagination.Params) (pagination.Page[Runner], error) {
	p.Limit = min(p.Limit, PageSize)
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[Runner]{
		Select: `SELECT r.id::text, r.name, r.instance, COALESCE(r.last_seen_at > now() - $2::interval, false),
		                r.version, r.last_seen_at, r.max_tasks,
		                (SELECT count(*) FROM tasks t WHERE t.runner_id = r.id AND t.state <> 'closed'), r.created_at
		         FROM runners r WHERE r.workspace_id = $1`,
		Args:    []any{workspaceID, onlineWindow.String()},
		TimeCol: "r.created_at", IDCol: "r.id",
		Scan: func(rows pgx.Rows) (Runner, error) {
			var r Runner
			return r, rows.Scan(&r.ID, &r.Name, &r.Instance, &r.Online, &r.Version, &r.LastSeenAt, &r.MaxTasks, &r.OpenTasks, &r.CreatedAt)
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
	return nil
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

// claim updates the runner's row and assigns it queued tasks, in one
// transaction. It returns how many tasks it claimed.
func (s *Service) claim(ctx context.Context, c caller, req runnerapi.PollRequest) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("tasks: begin poll: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// The row lock serialises polls of one runner, so two of them cannot
	// both fill the same free capacity.
	if _, err := tx.Exec(ctx,
		`UPDATE runners SET last_seen_at = now(), version = $2, preview_url = $3, max_tasks = $4 WHERE id = $1`,
		c.ID, req.RunnerVersion, req.PreviewURL, req.MaxTasks); err != nil {
		return 0, fmt.Errorf("tasks: runner seen: %w", err)
	}
	tag, err := tx.Exec(ctx,
		`WITH pick AS (
		   SELECT id FROM tasks
		   WHERE workspace_id = $2 AND runner_id IS NULL AND state = 'queued' AND desired = 'running'
		   ORDER BY created_at, id
		   LIMIT GREATEST($3 - (SELECT count(*) FROM tasks WHERE runner_id = $1 AND state <> 'closed'), 0)
		   FOR UPDATE SKIP LOCKED)
		 UPDATE tasks t SET runner_id = $1, updated_at = now() FROM pick WHERE t.id = pick.id`,
		c.ID, c.WorkspaceID, req.MaxTasks)
	if err != nil {
		return 0, fmt.Errorf("tasks: claim: %w", err)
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
	return int(tag.RowsAffected()), nil
}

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
		                  WHERE c.project_id = t.project_id AND c.approved_at IS NOT NULL), '{}')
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
			&x.t.Project, &x.t.BaseBranch, &x.t.PreviewHost, &x.enc, &x.t.ApprovedConfigs)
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
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET state = $2, detail = $3, updated_at = now(),
		        config_sha256 = CASE WHEN $4 = '' THEN config_sha256 ELSE $4 END,
		        closed_at = CASE WHEN $2 = 'closed' THEN now() ELSE closed_at END
		 WHERE id = $1`, taskID, rep.State, rep.Detail, cfgSHA); err != nil {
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
	err := s.pool.QueryRow(ctx,
		`SELECT workspace_id::text, repo, commit_sha, created_by::text FROM tasks
		 WHERE id = $1 AND runner_id = $2 AND state <> 'closed'`, taskID, c.ID,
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
