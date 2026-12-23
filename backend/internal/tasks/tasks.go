// Package tasks stores live previews ("tasks") and the runners that run
// them, and serves both the dashboard's API and the runner protocol
// (package runnerapi). The API keeps what users want (desired); runners
// report what is (state) and make the two match.
package tasks

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/kit/secrets"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

var (
	// ErrNotFound means no such task, runner or config visible to the caller.
	ErrNotFound = errors.New("tasks: not found")
	// ErrForbidden means the caller's role does not allow the change.
	ErrForbidden = errors.New("tasks: forbidden")
	// ErrNoRunner means the workspace has no runner to start a task on.
	ErrNoRunner = errors.New("tasks: workspace has no runner")
	// ErrNotReady means the preview cannot be opened in the task's state.
	ErrNotReady = errors.New("tasks: preview not ready")
	// ErrOpenTasks means a runner still has tasks that are not closed.
	ErrOpenTasks = errors.New("tasks: runner has open tasks")
	// ErrNoProject means the project is missing or not visible to the caller.
	ErrNoProject = errors.New("tasks: no such project")
	// ErrRepoNotInProject means the repo is not attached to the project.
	ErrRepoNotInProject = errors.New("tasks: repo not in project")
	// ErrNoRef means GitHub has no such branch or tag in the repo.
	ErrNoRef = errors.New("tasks: no such ref")
)

// PageSize bounds every list.
const PageSize = 50

// onlineWindow is how recently a runner must have polled to count as online.
const onlineWindow = 60 * time.Second

// idempotencyWindow is how long an Idempotency-Key returns the first task.
const idempotencyWindow = 24 * time.Hour

// Service reads and writes tasks and runners.
type Service struct {
	pool     *pgxpool.Pool
	vault    *secrets.Vault
	ws       *workspaces.Service
	projects *projects.Store
	agents   map[string]coding.Agent // by provider name

	stopPolls chan struct{} // closed when the server shuts down
	stopOnce  sync.Once
}

// New returns a Service. vault encrypts each task's preview key and the
// agent keys; agents are the coding agents by provider name.
func New(pool *pgxpool.Pool, vault *secrets.Vault, ws *workspaces.Service, store *projects.Store, agents map[string]coding.Agent) *Service {
	return &Service{pool: pool, vault: vault, ws: ws, projects: store, agents: agents, stopPolls: make(chan struct{})}
}

// StopPolls answers every held runner poll at once and stops new ones from
// waiting, so a shutdown is not held up by polls (up to PollWait) and they
// end with a valid answer instead of a cut connection.
func (s *Service) StopPolls() { s.stopOnce.Do(func() { close(s.stopPolls) }) }

// ProjectRef names a task's project.
type ProjectRef struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// UserRef names a user.
type UserRef struct {
	Login string `json:"login"`
}

// Summary is a task list row.
type Summary struct {
	ID        string      `json:"id"`
	Number    int64       `json:"number"`
	Title     string      `json:"title"`
	Project   *ProjectRef `json:"project"`
	Repo      string      `json:"repo"`
	Ref       string      `json:"ref"`
	Commit    string      `json:"commit"`
	Desired   string      `json:"desired"`
	State     string      `json:"state"`
	Detail    string      `json:"detail"`
	CreatedBy *UserRef    `json:"created_by"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

// RunnerRef is the runner a task is assigned to.
type RunnerRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// ConfigView is the preview.yml the runner found for a task.
type ConfigView struct {
	SHA256   string `json:"sha256"`
	Body     string `json:"body"`
	Approved bool   `json:"approved"`
}

// Event is one line of a task's timeline.
type Event struct {
	ID      int64     `json:"id"`
	At      time.Time `json:"at"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

// Detail is one task with its runner, config and timeline.
type Detail struct {
	Summary
	Runner     *RunnerRef  `json:"runner"`
	PreviewURL string      `json:"preview_url"`
	Config     *ConfigView `json:"config"`
	Events     []Event     `json:"events"`
	CanDelete  bool        `json:"can_delete"`
	CanApprove bool        `json:"can_approve"`
	Agent      *TaskAgent  `json:"agent"`
	CanMessage bool        `json:"can_message"`
}

// maxTimeline is how many events a task's detail shows.
const maxTimeline = 200

// visibleTask is the SQL condition for "member $2 of workspace $1 (who
// manages it when $3) may see task t". t is joined to its project as p (LEFT
// JOIN). A task whose project was deleted stays visible to its creator and
// to owners and admins, so its preview can still be deleted.
const visibleTask = `t.workspace_id = $1 AND (
	(t.project_id IS NULL AND ($3 OR t.created_by = $2))
	OR (p.id IS NOT NULL AND ` + projects.Visible + `))`

const summaryCols = `t.id::text, t.number, t.title, p.slug, p.name, t.repo, t.ref, t.commit_sha,
	t.desired, t.state, t.detail, u.login, t.created_at, t.updated_at`

const summaryFrom = `FROM tasks t
	LEFT JOIN projects p ON p.id = t.project_id
	LEFT JOIN users u ON u.id = t.created_by`

func scanSummary(row pgx.Row, extra ...any) (Summary, error) {
	var s Summary
	var slug, name, login *string
	dest := append([]any{&s.ID, &s.Number, &s.Title, &slug, &name, &s.Repo, &s.Ref, &s.Commit,
		&s.Desired, &s.State, &s.Detail, &login, &s.CreatedAt, &s.UpdatedAt}, extra...)
	if err := row.Scan(dest...); err != nil {
		return s, err
	}
	if slug != nil {
		s.Project = &ProjectRef{Slug: *slug, Name: *name}
	}
	if login != nil {
		s.CreatedBy = &UserRef{Login: *login}
	}
	return s, nil
}

// List returns one page of the tasks the caller may see, newest first.
func (s *Service) List(ctx context.Context, cur workspaces.Current, userID string, p pagination.Params) (pagination.Page[Summary], error) {
	p.Limit = min(p.Limit, PageSize)
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[Summary]{
		Select:  `SELECT ` + summaryCols + ` ` + summaryFrom + ` WHERE ` + visibleTask,
		Args:    []any{cur.ID, userID, cur.CanManage()},
		TimeCol: "t.created_at", IDCol: "t.id",
		Scan: func(r pgx.Rows) (Summary, error) { return scanSummary(r) },
		Key:  func(t Summary) (time.Time, string) { return t.CreatedAt, t.ID },
	})
	if err != nil {
		return page, fmt.Errorf("tasks: list: %w", err)
	}
	return page, nil
}

// Get returns a task the caller may see.
func (s *Service) Get(ctx context.Context, cur workspaces.Current, userID, id string) (Detail, error) {
	var d Detail
	var createdBy, runnerID, runnerName, previewTmpl, cfgBody *string
	var runnerOnline *bool
	var previewHost, cfgSHA string
	var cfgApproved bool
	row := s.pool.QueryRow(ctx,
		`SELECT `+summaryCols+`, t.created_by::text, r.id::text, r.name, r.last_seen_at > now() - $5::interval, r.preview_url,
		        t.preview_host, t.config_sha256, c.body, c.approved_at IS NOT NULL
		 `+summaryFrom+`
		 LEFT JOIN runners r ON r.id = t.runner_id
		 LEFT JOIN preview_configs c ON c.project_id = t.project_id AND c.sha256 = t.config_sha256
		 WHERE `+visibleTask+` AND t.id = $4`,
		cur.ID, userID, cur.CanManage(), id, onlineWindow.String())
	sum, err := scanSummary(row, &createdBy, &runnerID, &runnerName, &runnerOnline, &previewTmpl,
		&previewHost, &cfgSHA, &cfgBody, &cfgApproved)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, fmt.Errorf("tasks: get: %w", err)
	}
	d.Summary = sum
	if runnerID != nil {
		d.Runner = &RunnerRef{ID: *runnerID, Name: *runnerName, Online: runnerOnline != nil && *runnerOnline}
		if sum.State == runnerapi.StateReady && *previewTmpl != "" {
			d.PreviewURL = previewURL(*previewTmpl, previewHost)
		}
	}
	if cfgBody != nil {
		d.Config = &ConfigView{SHA256: cfgSHA, Body: *cfgBody, Approved: cfgApproved}
	}
	d.CanDelete = cur.CanManage() || (createdBy != nil && *createdBy == userID)
	d.CanApprove = cur.CanManage() && d.Config != nil && !d.Config.Approved && sum.Project != nil
	d.CanMessage = canMessage(cur, userID, createdBy)
	if d.Agent, err = s.taskAgent(ctx, id); err != nil {
		return d, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, at, level, message FROM (
		   SELECT id, at, level, message FROM task_events WHERE task_id = $1 ORDER BY id DESC LIMIT $2
		 ) e ORDER BY id`, id, maxTimeline)
	if err != nil {
		return d, fmt.Errorf("tasks: events: %w", err)
	}
	d.Events, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		var e Event
		return e, r.Scan(&e.ID, &e.At, &e.Level, &e.Message)
	})
	if err != nil {
		return d, fmt.Errorf("tasks: scan events: %w", err)
	}
	if d.Events == nil {
		d.Events = []Event{}
	}
	return d, nil
}

// previewURL fills a runner's link template with a task's host.
func previewURL(tmpl, host string) string {
	return strings.TrimRight(strings.ReplaceAll(tmpl, "{host}", host), "/")
}

// CreateInput is a validated POST /api/tasks body.
type CreateInput struct {
	Project        string // slug
	Repo           string // owner/name
	Ref            string
	Title          string        // "" defaults to Ref
	IdempotencyKey string        // "" when absent
	Message        *MessageInput // the first message for the agent; nil = none
}

// Create starts a preview of in.Repo at in.Ref and returns the task's id.
// With an IdempotencyKey the caller already used within 24 hours, it
// returns that first task instead.
func (s *Service) Create(ctx context.Context, cur workspaces.Current, userID string, in CreateInput) (string, error) {
	if in.IdempotencyKey != "" {
		if id, err := s.byIdempotencyKey(ctx, s.pool, cur.ID, userID, in.IdempotencyKey); err != nil || id != "" {
			return id, err
		}
	}
	p, err := s.projects.Get(ctx, cur.ID, userID, in.Project)
	if errors.Is(err, projects.ErrNotFound) {
		return "", ErrNoProject
	}
	if err != nil {
		return "", fmt.Errorf("tasks: project: %w", err)
	}
	repo := ""
	for _, r := range p.Repos {
		if strings.EqualFold(r.FullName, in.Repo) {
			repo = strings.ToLower(r.FullName)
		}
	}
	if repo == "" {
		return "", ErrRepoNotInProject
	}
	var hasRunner bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runners WHERE workspace_id = $1)`, cur.ID).Scan(&hasRunner); err != nil {
		return "", fmt.Errorf("tasks: runner check: %w", err)
	}
	if !hasRunner {
		return "", ErrNoRunner
	}
	gh, err := s.ws.GitHub(ctx, cur.ID, userID)
	if err != nil {
		return "", fmt.Errorf("tasks: github client: %w", err)
	}
	commit, err := gh.RefCommit(ctx, repo, in.Ref)
	if errors.Is(err, github.ErrNotFound) || errors.Is(err, github.ErrInvalid) {
		return "", ErrNoRef
	}
	if err != nil {
		return "", fmt.Errorf("tasks: resolve ref: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", fmt.Errorf("tasks: preview key: %w", err)
	}
	sealed, err := s.vault.Encrypt(key)
	if err != nil {
		return "", fmt.Errorf("tasks: encrypt preview key: %w", err)
	}
	title := in.Title
	if title == "" {
		title = truncate(in.Ref, 200)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// The workspace row lock serialises creates: numbers stay gap-free and a
	// repeated Idempotency-Key cannot race past the check below.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM workspaces WHERE id = $1 FOR UPDATE`, cur.ID); err != nil {
		return "", fmt.Errorf("tasks: lock workspace: %w", err)
	}
	if in.IdempotencyKey != "" {
		if id, err := s.byIdempotencyKey(ctx, tx, cur.ID, userID, in.IdempotencyKey); err != nil || id != "" {
			return id, err
		}
	}
	var number int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(number), 0) + 1 FROM tasks WHERE workspace_id = $1`, cur.ID).Scan(&number); err != nil {
		return "", fmt.Errorf("tasks: next number: %w", err)
	}
	var id string
	err = tx.QueryRow(ctx,
		`INSERT INTO tasks (workspace_id, project_id, number, title, created_by, repo, ref, commit_sha,
		                    preview_host, preview_key_enc, idempotency_key)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id::text`,
		cur.ID, p.ID, number, title, userID, repo, in.Ref, commit,
		previewHost(number, p.Slug), base64.StdEncoding.EncodeToString(sealed), in.IdempotencyKey,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("tasks: insert: %w", err)
	}
	if in.Message != nil {
		if _, err := startAgent(ctx, tx, cur.ID, userID, id, &p.ID, "", "", *in.Message, false); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("tasks: commit: %w", err)
	}
	return id, nil
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Service) byIdempotencyKey(ctx context.Context, q querier, workspaceID, userID, key string) (string, error) {
	var id string
	err := q.QueryRow(ctx,
		`SELECT id::text FROM tasks WHERE workspace_id = $1 AND created_by = $2 AND idempotency_key = $3
		 AND created_at > now() - $4::interval ORDER BY created_at LIMIT 1`,
		workspaceID, userID, key, idempotencyWindow.String()).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("tasks: idempotency key: %w", err)
	}
	return id, nil
}

// previewHost is "<number>-<slug, cut to 30>-<10 random base32 letters>":
// unguessable, and at most 61 characters, inside one DNS label.
func previewHost(number int64, slug string) string {
	if len(slug) > 30 {
		slug = strings.TrimRight(slug[:30], "-")
	}
	return strconv.FormatInt(number, 10) + "-" + slug + "-" + strings.ToLower(rand.Text()[:10])
}

// truncate cuts s to at most n characters.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// lockGenerations makes generations commit in the order they are drawn: a
// transaction that bumps generations takes this lock first (before any row
// lock, so it cannot deadlock) and holds it to commit. A runner that has seen
// generation N then never misses a change numbered below N that commits
// later, so its held poll wakes for every change.
//
// ponytail: one lock for every workspace's deletes and approvals, which are
// rare user actions; key it by workspace if they ever queue behind each other.
func lockGenerations(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('shiplog.task_generation'))`); err != nil {
		return fmt.Errorf("tasks: lock generations: %w", err)
	}
	return nil
}

// Delete asks for the task's preview to be removed. A task no runner ever
// claimed is closed at once. Repeating it is harmless.
func (s *Service) Delete(ctx context.Context, cur workspaces.Current, userID, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	var createdBy *string
	var desired, state string
	err = tx.QueryRow(ctx,
		`SELECT t.created_by::text, t.desired, t.state FROM tasks t
		 LEFT JOIN projects p ON p.id = t.project_id
		 WHERE `+visibleTask+` AND t.id = $4 FOR UPDATE OF t`,
		cur.ID, userID, cur.CanManage(), id).Scan(&createdBy, &desired, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load for delete: %w", err)
	}
	if !cur.CanManage() && (createdBy == nil || *createdBy != userID) {
		return ErrForbidden
	}
	if desired == runnerapi.DesiredDeleted || state == runnerapi.StateClosed {
		return nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET desired = 'deleted', generation = nextval('task_generation_seq'), updated_at = now(),
		        state = CASE WHEN runner_id IS NULL THEN 'closed' ELSE state END,
		        closed_at = CASE WHEN runner_id IS NULL THEN now() ELSE closed_at END
		 WHERE id = $1`, id); err != nil {
		return fmt.Errorf("tasks: delete: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit delete: %w", err)
	}
	return nil
}

// Open returns a link that signs the caller in to a ready preview for
// runnerapi.TicketTTL.
func (s *Service) Open(ctx context.Context, cur workspaces.Current, userID, id string, now time.Time) (string, error) {
	var state, desired, host, keyEnc string
	var tmpl *string
	err := s.pool.QueryRow(ctx,
		`SELECT t.state, t.desired, t.preview_host, t.preview_key_enc, r.preview_url FROM tasks t
		 LEFT JOIN projects p ON p.id = t.project_id
		 LEFT JOIN runners r ON r.id = t.runner_id
		 WHERE `+visibleTask+` AND t.id = $4`,
		cur.ID, userID, cur.CanManage(), id).Scan(&state, &desired, &host, &keyEnc, &tmpl)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("tasks: load for open: %w", err)
	}
	if state != runnerapi.StateReady || desired != runnerapi.DesiredRunning || tmpl == nil || *tmpl == "" {
		return "", ErrNotReady
	}
	key, err := s.previewKey(keyEnc)
	if err != nil {
		return "", err
	}
	return previewURL(*tmpl, host) + runnerapi.TicketPath + "?" + runnerapi.TicketParam + "=" +
		runnerapi.NewTicket(key, host, now), nil
}

func (s *Service) previewKey(enc string) ([]byte, error) {
	sealed, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, fmt.Errorf("tasks: decode preview key: %w", err)
	}
	key, err := s.vault.Decrypt(sealed)
	if err != nil {
		return nil, fmt.Errorf("tasks: decrypt preview key: %w", err)
	}
	return key, nil
}

// Approve lets the project run the preview.yml with this sha256 and wakes
// the runners of the project's open tasks. Approving twice is harmless.
func (s *Service) Approve(ctx context.Context, cur workspaces.Current, userID, slug, sha string) error {
	if !cur.CanManage() {
		return ErrForbidden
	}
	p, err := s.projects.Get(ctx, cur.ID, userID, slug)
	if errors.Is(err, projects.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: project: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	var approvedBefore bool
	err = tx.QueryRow(ctx,
		`SELECT approved_at IS NOT NULL FROM preview_configs WHERE project_id = $1 AND sha256 = $2 FOR UPDATE`,
		p.ID, sha).Scan(&approvedBefore)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load config: %w", err)
	}
	if approvedBefore {
		return nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE preview_configs SET approved_by = $3, approved_at = now() WHERE project_id = $1 AND sha256 = $2`,
		p.ID, sha, userID); err != nil {
		return fmt.Errorf("tasks: approve: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET generation = nextval('task_generation_seq'), updated_at = now() WHERE project_id = $1 AND state <> 'closed'`,
		p.ID); err != nil {
		return fmt.Errorf("tasks: wake tasks: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit approve: %w", err)
	}
	return nil
}
