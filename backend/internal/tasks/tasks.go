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
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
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
	// ErrQueueFull means the person has as many queued tasks as allowed.
	ErrQueueFull = errors.New("tasks: queue full")
	// ErrBackendInUse means a shared backend still has UI-only tasks.
	ErrBackendInUse = errors.New("tasks: backend in use")
)

// queueFull is ErrQueueFull with the count the person sees.
type queueFull struct{ queued int }

func (e queueFull) Error() string {
	return fmt.Sprintf("You have %d tasks waiting. Wait for one to start, or delete one.", e.queued)
}

func (e queueFull) Is(target error) bool { return target == ErrQueueFull }

// errNoDefaultBranch: a UI-only task needs the head of the repo's default
// branch for its shared backend.
var errNoDefaultBranch = fieldError("settings.type", "The repo's default branch is not known yet; sync the project first.")

// PageSize bounds every list.
const PageSize = 50

// onlineWindow is how recently a runner must have polled to count as online.
const onlineWindow = 60 * time.Second

// idempotencyWindow is how long an Idempotency-Key returns the first task.
const idempotencyWindow = 24 * time.Hour

// Options are the install's task settings (contracts m3 §9).
type Options struct {
	Instance  plan.Instance // defaults and ceilings of memory and disk
	MaxQueued int           // queued tasks per person when no task limit says otherwise
	// InstallAdmins are the numeric GitHub account ids that may create,
	// edit and delete install runners (contracts m4 §5.1).
	InstallAdmins []int64
	// Git is the git host of pushes, pull requests and PR previews
	// (milestone 5); nil acts as gitprovider.ErrNoApp for every workspace.
	Git gitprovider.Factory
	// PublicURL is the dashboard's origin (SHIPLOG_PUBLIC_URL), for links in
	// PR bodies and comments.
	PublicURL string
	// GitHubWebURL is the github.com origin (config.GitHubWebURL), for the
	// "new file" link of a config draft (milestone 7).
	GitHubWebURL string
}

// Service reads and writes tasks and runners.
type Service struct {
	pool     *pgxpool.Pool
	vault    *secrets.Vault
	ws       *workspaces.Service
	projects *projects.Store
	agents   map[string]coding.Agent // by provider name
	opts     Options

	stopPolls chan struct{} // closed when the server shuts down
	stopOnce  sync.Once
}

// New returns a Service. vault encrypts each task's preview key and the
// agent keys; agents are the coding agents by provider name; opts are
// checked by the caller (plan.Instance.Check).
func New(pool *pgxpool.Pool, vault *secrets.Vault, ws *workspaces.Service, store *projects.Store, agents map[string]coding.Agent, opts Options) *Service {
	return &Service{pool: pool, vault: vault, ws: ws, projects: store, agents: agents, opts: opts, stopPolls: make(chan struct{})}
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
	Kind      string      `json:"kind"` // runnerapi.KindTask | KindBackend
	Type      string      `json:"type"` // runnerapi.TypeFull | TypeUI
	// AgentName is "" or the provider. In Detail, the agent object
	// (Detail.Agent, milestone 2) takes the "agent" key instead.
	AgentName string `json:"agent"`
	MemoryMiB int    `json:"memory_mib"`
	// Milestone 5: the task's pull request; PRState is "", open, closed or
	// merged.
	PRNumber *int   `json:"pr_number"`
	PRURL    string `json:"pr_url"`
	PRState  string `json:"pr_state"`
	// Milestone 6: when the task last fell asleep; nil unless asleep.
	AsleepSince *time.Time `json:"asleep_since"`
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

	Settings    runnerapi.Settings `json:"settings"`
	Sources     plan.Sources       `json:"sources"`
	Choices     []runnerapi.Choice `json:"choices"`
	Resources   []TaskResource     `json:"resources"`
	Backend     *BackendRef        `json:"backend"`  // a UI-only task's shared backend
	UITasks     int                `json:"ui_tasks"` // a backend's UI-only tasks
	DiskUsedMiB int                `json:"disk_used_mib"`

	// Template is the template the task was made from (milestone 4); nil
	// when none.
	Template *TemplateRef `json:"template"`

	// Milestone 5 (contracts m5 §6).
	Branch           string       `json:"branch"`
	PullRequest      *PullRequest `json:"pull_request"`
	Push             *Push        `json:"push"` // the latest push request
	Unpushed         bool         `json:"unpushed"`
	CanPush          bool         `json:"can_push"`
	CanApproveCommit bool         `json:"can_approve_commit"`

	// Milestone 6: asleep for runnerapi.AskDeleteAfter and CanDelete.
	AskDelete bool `json:"ask_delete"`
}

// PullRequest is Detail.pull_request.
type PullRequest struct {
	Number      int    `json:"number"`
	URL         string `json:"url"`
	State       string `json:"state"`
	Fork        bool   `json:"fork"`
	HeadSHA     string `json:"head_sha"`
	ApprovedSHA string `json:"approved_sha"`
}

// TaskResource is one cleanup-ledger row of a task.
type TaskResource struct {
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	State     string    `json:"state"`
	Shared    bool      `json:"shared"`
	Attempts  int       `json:"attempts"`
	Error     string    `json:"error"`
	UpdatedAt time.Time `json:"updated_at"`
	Stuck     bool      `json:"stuck"` // attempts >= runnerapi.FailedAttempts
}

// BackendRef names a UI-only task's shared backend.
type BackendRef struct {
	ID     string `json:"id"`
	Number int64  `json:"number"`
	State  string `json:"state"`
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
	t.desired, t.state, t.detail, u.login, t.created_at, t.updated_at, t.kind, t.type, t.agent, t.memory_mib,
	t.pr_number, t.pr_url, t.pr_state, t.asleep_since`

const summaryFrom = `FROM tasks t
	LEFT JOIN projects p ON p.id = t.project_id
	LEFT JOIN users u ON u.id = t.created_by`

func scanSummary(row pgx.Row, extra ...any) (Summary, error) {
	var s Summary
	var slug, name, login *string
	dest := append([]any{&s.ID, &s.Number, &s.Title, &slug, &name, &s.Repo, &s.Ref, &s.Commit,
		&s.Desired, &s.State, &s.Detail, &login, &s.CreatedAt, &s.UpdatedAt, &s.Kind, &s.Type, &s.AgentName, &s.MemoryMiB,
		&s.PRNumber, &s.PRURL, &s.PRState, &s.AsleepSince}, extra...)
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

// ListFilter narrows a task list; "" fields do not filter. Values are
// checked by the handler (parseListFilter).
type ListFilter struct {
	Project string // slug
	State   string // a task state, or "open" (not closed)
	Type    string // runnerapi.TypeFull, TypeUI, or "backend" (kind backend)
	Agent   string // a provider, or "none"
}

// List returns one page of the tasks the caller may see, newest first.
func (s *Service) List(ctx context.Context, cur workspaces.Current, userID string, f ListFilter, p pagination.Params) (pagination.Page[Summary], error) {
	p.Limit = min(p.Limit, PageSize)
	where := visibleTask
	args := []any{cur.ID, userID, cur.CanManage()}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	if f.Project != "" {
		where += ` AND p.slug = ` + arg(f.Project)
	}
	switch f.State {
	case "":
	case "open":
		where += ` AND t.state <> 'closed'`
	default:
		where += ` AND t.state = ` + arg(f.State)
	}
	switch f.Type {
	case "":
	case runnerapi.KindBackend:
		where += ` AND t.kind = 'backend'`
	default:
		where += ` AND t.kind = 'task' AND t.type = ` + arg(f.Type)
	}
	switch f.Agent {
	case "":
	case "none":
		where += ` AND t.agent = ''`
	default:
		where += ` AND t.agent = ` + arg(f.Agent)
	}
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[Summary]{
		Select:  `SELECT ` + summaryCols + ` ` + summaryFrom + ` WHERE ` + where,
		Args:    args,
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
	var backendID, backendState *string
	var backendNumber *int64
	var templateID *string
	var templateName string
	var prFork bool
	var prHead, prApproved string
	row := s.pool.QueryRow(ctx,
		`SELECT `+summaryCols+`, t.created_by::text, r.id::text, r.name, r.last_seen_at > now() - $5::interval, r.preview_url,
		        t.preview_host, t.config_sha256, c.body, c.approved_at IS NOT NULL,
		        t.settings, t.sources, t.choices, t.disk_used_mib, b.id::text, b.number, b.state,
		        (SELECT count(*) FROM tasks ut WHERE `+backendUsers("t.id")+`), t.template_id::text, t.template_name,
		        t.branch, t.pr_fork, t.pr_head_sha, t.pr_approved_sha, `+unpushed+`
		 `+summaryFrom+`
		 LEFT JOIN runners r ON r.id = t.runner_id
		 LEFT JOIN preview_configs c ON c.project_id = t.project_id AND c.sha256 = t.config_sha256
		 LEFT JOIN tasks b ON b.id = t.backend_task_id
		 WHERE `+visibleTask+` AND t.id = $4`,
		cur.ID, userID, cur.CanManage(), id, onlineWindow.String())
	sum, err := scanSummary(row, &createdBy, &runnerID, &runnerName, &runnerOnline, &previewTmpl,
		&previewHost, &cfgSHA, &cfgBody, &cfgApproved,
		&d.Settings, &d.Sources, &d.Choices, &d.DiskUsedMiB, &backendID, &backendNumber, &backendState, &d.UITasks, &templateID, &templateName,
		&d.Branch, &prFork, &prHead, &prApproved, &d.Unpushed)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, fmt.Errorf("tasks: get: %w", err)
	}
	d.Summary = sum
	d.Settings.Normalize()
	fillM4Defaults(&d.Settings, d.Sources)
	if templateName != "" {
		d.Template = &TemplateRef{Name: templateName}
		if templateID != nil {
			d.Template.ID = *templateID
		} else if b, ok := builtinByName(templateName); ok {
			d.Template.ID = b.ID
		}
	}
	if backendID != nil {
		d.Backend = &BackendRef{ID: *backendID, Number: *backendNumber, State: *backendState}
	}
	if d.Choices == nil {
		d.Choices = []runnerapi.Choice{}
	}
	if d.Resources, err = s.resources(ctx, id); err != nil {
		return d, err
	}
	if runnerID != nil {
		d.Runner = &RunnerRef{ID: *runnerID, Name: *runnerName, Online: runnerOnline != nil && *runnerOnline}
		// A shared backend has no public link (contract §5.2): the runner
		// registers no route for it.
		if openable(sum.State) && sum.Kind != runnerapi.KindBackend && *previewTmpl != "" {
			d.PreviewURL = previewURL(*previewTmpl, previewHost)
		}
	}
	if cfgBody != nil {
		d.Config = &ConfigView{SHA256: cfgSHA, Body: *cfgBody, Approved: cfgApproved}
	}
	d.CanDelete = cur.CanManage() || (createdBy != nil && *createdBy == userID)
	d.AskDelete = askDelete(sum.AsleepSince, d.CanDelete, time.Now())
	d.CanApprove = cur.CanManage() && d.Config != nil && !d.Config.Approved && sum.Project != nil
	d.CanMessage = canMessage(cur, userID, sum.Kind, createdBy)
	if sum.PRNumber != nil {
		d.PullRequest = &PullRequest{Number: *sum.PRNumber, URL: sum.PRURL, State: sum.PRState, Fork: prFork,
			HeadSHA: prHead, ApprovedSHA: prApproved}
	}
	d.CanPush = sum.AgentName != "" && d.CanMessage && sum.Desired == runnerapi.DesiredRunning && sum.State != runnerapi.StateClosed
	d.CanApproveCommit = cur.CanManage() && sum.Kind == runnerapi.KindPR && prFork && prHead != "" && prHead != prApproved &&
		sum.Desired == runnerapi.DesiredRunning
	if d.Push, err = latestPush(ctx, s.pool, id); err != nil {
		return d, err
	}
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

// fillM4Defaults gives tasks stored before milestone 4 the agent they ran
// (the built-in one, as loadTask assumes), tasks from before milestone 6
// the idle time the runner applies to them, and built_in sources for the
// fields they lack, so the API agrees with the runner and Compare.
func fillM4Defaults(st *runnerapi.Settings, src plan.Sources) {
	if st.Agent == "" {
		st.Agent = plan.Agents[0]
	}
	if st.IdleMinutes == 0 {
		st.IdleMinutes = runnerapi.DefaultIdleMinutes
	}
	if src == nil {
		return
	}
	for _, k := range []string{"agent", "model", "prompt_before", "prompt_after", "labels", "idle_minutes"} {
		if _, ok := src[k]; !ok {
			src[k] = plan.SourceBuiltIn
		}
	}
}

// openable: the preview has a link; a sleeping one wakes when opened.
func openable(state string) bool {
	return state == runnerapi.StateReady || state == runnerapi.StateAsleep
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
	Settings       plan.Partial  // the task's own settings layer
	// Template is the chosen template (milestone 4): "" = none, a
	// task_templates id, or "builtin:<slug>" (contracts m4 §3.2).
	Template string
}

// Create starts a preview of in.Repo at in.Ref and returns the task's id.
// With an IdempotencyKey the caller already used within 24 hours, it
// returns that first task instead. A UI-only task gets the project repo's
// shared backend in the same transaction (contracts m3 §5.2).
func (s *Service) Create(ctx context.Context, cur workspaces.Current, userID string, in CreateInput) (string, error) {
	// A retry returns the first task before anything that may have changed
	// since (template deleted, repo removed, ceiling lowered) can refuse it.
	if in.IdempotencyKey != "" {
		if id, err := s.byIdempotencyKey(ctx, s.pool, cur.ID, userID, in.IdempotencyKey); err != nil || id != "" {
			return id, err
		}
	}
	p, repo, err := s.projectRepo(ctx, cur, userID, in.Project, in.Repo)
	if err != nil {
		return "", err
	}
	settings, sources, chosen, _, err := s.merge(ctx, cur.ID, p.ID, in)
	if err != nil {
		return "", err
	}
	var msg *MessageInput
	if in.Message != nil {
		m := *in.Message
		if m.Body, err = joinPrompt(settings, m.Body); err != nil {
			return "", err
		}
		msg = &m
	}
	var hasRunner, hasLabels bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM runners r WHERE `+usableRunner+`),
		        EXISTS (SELECT 1 FROM runners r WHERE `+usableRunner+` AND r.labels @> $2::text[])`,
		cur.ID, settings.Labels).Scan(&hasRunner, &hasLabels); err != nil {
		return "", fmt.Errorf("tasks: runner check: %w", err)
	}
	if !hasRunner {
		return "", ErrNoRunner
	}
	if !hasLabels {
		return "", fieldError("settings.labels", noLabelsMessage(settings.Labels))
	}
	// Checked again under the workspace lock; this one spares GitHub calls.
	if err := s.checkQueue(ctx, s.pool, cur.ID, userID); err != nil {
		return "", err
	}
	gh, err := s.ws.GitHub(ctx, cur.ID, userID)
	if err != nil {
		return "", fmt.Errorf("tasks: github client: %w", err)
	}
	commit, err := refCommit(ctx, gh, repo.FullName, in.Ref)
	if err != nil {
		return "", err
	}
	var baseHead string
	if settings.Type == runnerapi.TypeUI {
		if repo.DefaultBranch == "" {
			return "", errNoDefaultBranch
		}
		if baseHead, err = refCommit(ctx, gh, repo.FullName, repo.DefaultBranch); errors.Is(err, ErrNoRef) {
			return "", errNoDefaultBranch
		} else if err != nil {
			return "", err
		}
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
	if settings.Type == runnerapi.TypeUI {
		// Retiring an old backend bumps a generation; this lock goes first.
		if err := lockGenerations(ctx, tx); err != nil {
			return "", err
		}
	}
	// The workspace row lock serialises creates: numbers stay gap-free, the
	// queue limit holds and a repeated Idempotency-Key cannot race past the
	// check below.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM workspaces WHERE id = $1 FOR UPDATE`, cur.ID); err != nil {
		return "", fmt.Errorf("tasks: lock workspace: %w", err)
	}
	if in.IdempotencyKey != "" {
		if id, err := s.byIdempotencyKey(ctx, tx, cur.ID, userID, in.IdempotencyKey); err != nil || id != "" {
			return id, err
		}
	}
	if err := s.checkQueue(ctx, tx, cur.ID, userID); err != nil {
		return "", err
	}
	nt := newTask{
		workspaceID: cur.ID, projectID: p.ID, slug: p.Slug, kind: runnerapi.KindTask, title: title, createdBy: &userID,
		repo: repo.FullName, ref: in.Ref, commit: commit, settings: settings, sources: sources, idempotencyKey: in.IdempotencyKey,
	}
	if chosen != nil {
		nt.templateName = chosen.Name
		if !strings.HasPrefix(chosen.ID, builtinPrefix) { // a built-in has no row; its reserved name finds it again
			nt.templateID = &chosen.ID
		}
	}
	if settings.Type == runnerapi.TypeUI {
		backendID, err := s.sharedBackend(ctx, tx, cur.ID, p.ID, p.Slug, repo.FullName, repo.DefaultBranch, baseHead)
		if err != nil {
			return "", err
		}
		nt.backendID = &backendID
	}
	id, err := s.insertTask(ctx, tx, nt)
	if err != nil {
		return "", err
	}
	if msg != nil {
		if _, err := startAgent(ctx, tx, cur.ID, userID, id, &p.ID, settings.Agent, "", settings.Model, *msg, "", false); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("tasks: commit: %w", err)
	}
	return id, nil
}

// merge gives a task's final settings from the project's default template,
// the chosen template and the task's own layer, in that order (contracts m4
// §3.2). A stored template that no longer passes is a 422 with its field.
func (s *Service) merge(ctx context.Context, workspaceID, projectID string, in CreateInput) (runnerapi.Settings, plan.Sources, *TemplateRef, *TemplateRef, error) {
	layers, chosen, def, err := s.templateLayers(ctx, workspaceID, projectID, in.Template)
	if err != nil {
		return runnerapi.Settings{}, nil, nil, nil, err
	}
	settings, sources, err := plan.Merge(s.opts.Instance, append(layers, plan.Layer{Source: plan.SourceTask, Partial: in.Settings})...)
	return settings, sources, chosen, def, err
}

// joinPrompt wraps the first prompt in the settings' text before and after
// it, the non-empty parts joined by a blank line.
func joinPrompt(settings runnerapi.Settings, prompt string) (string, error) {
	var parts []string
	for _, p := range []string{settings.PromptBefore, prompt, settings.PromptAfter} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	body := strings.Join(parts, "\n\n")
	if len(body) > coding.MaxPrompt {
		return "", fieldError("prompt", "Too long together with the template's text before and after it.")
	}
	return body, nil
}

// usableRunner is "runner r may take tasks of workspace $1": its own, or an
// install runner when the workspace allows them (contracts m4 §5.3).
const usableRunner = `(r.workspace_id = $1 OR (r.workspace_id IS NULL AND
	EXISTS (SELECT 1 FROM workspaces uw WHERE uw.id = $1 AND uw.install_runners)))`

func noLabelsMessage(labels []string) string {
	return "No runner has all of these labels: " + strings.Join(labels, ", ") + "."
}

// projectRepo finds a project the caller may see and one of its repos; the
// repo's FullName comes back in lower case.
func (s *Service) projectRepo(ctx context.Context, cur workspaces.Current, userID, slug, fullName string) (projects.Project, projects.Repo, error) {
	p, err := s.projects.Get(ctx, cur.ID, userID, slug)
	if errors.Is(err, projects.ErrNotFound) {
		return p, projects.Repo{}, ErrNoProject
	}
	if err != nil {
		return p, projects.Repo{}, fmt.Errorf("tasks: project: %w", err)
	}
	for _, r := range p.Repos {
		if strings.EqualFold(r.FullName, fullName) {
			r.FullName = strings.ToLower(r.FullName)
			return p, r, nil
		}
	}
	return p, projects.Repo{}, ErrRepoNotInProject
}

// refCommit resolves a branch or tag; ErrNoRef when GitHub has none.
func refCommit(ctx context.Context, gh *github.Client, repo, ref string) (string, error) {
	commit, err := gh.RefCommit(ctx, repo, ref)
	if errors.Is(err, github.ErrNotFound) || errors.Is(err, github.ErrInvalid) {
		return "", ErrNoRef
	}
	if err != nil {
		return "", fmt.Errorf("tasks: resolve ref: %w", err)
	}
	return commit, nil
}

// checkQueue refuses a new task when the person already has as many queued
// as their limit (contracts m3 §5.4).
func (s *Service) checkQueue(ctx context.Context, q querier, workspaceID, userID string) error {
	var queued, limit int
	if err := q.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM tasks WHERE workspace_id = $1 AND created_by = $2 AND `+queuedTask+`),
		        COALESCE((SELECT max_queued FROM task_limits WHERE workspace_id = $1 AND user_id = $2),
		                 (SELECT max_queued FROM task_limits WHERE workspace_id = $1 AND user_id IS NULL), $3)`,
		workspaceID, userID, s.opts.MaxQueued).Scan(&queued, &limit); err != nil {
		return fmt.Errorf("tasks: queue check: %w", err)
	}
	if queued >= limit {
		return queueFull{queued}
	}
	return nil
}

// queuedTask is "a person's task waiting for a runner" (contracts m3 §5.4).
const queuedTask = `kind = 'task' AND state = 'queued' AND desired = 'running' AND runner_id IS NULL`

// wakeTask is the SET list that makes a task's runner look at it again. A
// failed task that gave its slot back has no runner: it queues again.
const wakeTask = `generation = nextval('task_generation_seq'), updated_at = now(),
	detail = CASE WHEN state = 'failed' AND runner_id IS NULL THEN '' ELSE detail END,
	state = CASE WHEN state = 'failed' AND runner_id IS NULL THEN 'queued' ELSE state END`

// backendUsers is the SQL condition "task ut uses the backend <id>": a
// UI-only task that is not closed and still wanted.
func backendUsers(id string) string {
	return `ut.backend_task_id = ` + id + ` AND ut.state <> 'closed' AND ut.desired = 'running'`
}

// newTask is a row for insertTask.
type newTask struct {
	workspaceID, projectID, slug, kind, title string
	createdBy, backendID, templateID          *string // nil = NULL
	repo, ref, commit, idempotencyKey         string
	settings                                  runnerapi.Settings
	sources                                   plan.Sources
	templateName                              string
	pr                                        *gitprovider.PR // kind pr: the PR it previews
}

// insertTask inserts a task with the workspace's next number and a new
// preview key. The caller holds the workspace row lock.
func (s *Service) insertTask(ctx context.Context, tx pgx.Tx, n newTask) (string, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", fmt.Errorf("tasks: preview key: %w", err)
	}
	sealed, err := s.vault.Encrypt(key)
	if err != nil {
		return "", fmt.Errorf("tasks: encrypt preview key: %w", err)
	}
	var number int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(number), 0) + 1 FROM tasks WHERE workspace_id = $1`, n.workspaceID).Scan(&number); err != nil {
		return "", fmt.Errorf("tasks: next number: %w", err)
	}
	var id string
	var prNumber *int
	var pr gitprovider.PR
	if n.pr != nil {
		pr, prNumber = *n.pr, &n.pr.Number
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO tasks (workspace_id, project_id, number, title, created_by, repo, ref, commit_sha,
		                    preview_host, preview_key_enc, idempotency_key, kind, settings, sources, backend_task_id,
		                    template_id, template_name, pr_number, pr_url, pr_state, pr_head_sha, pr_fork)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
		 RETURNING id::text`,
		n.workspaceID, n.projectID, number, n.title, n.createdBy, n.repo, n.ref, n.commit,
		previewHost(number, n.slug), base64.StdEncoding.EncodeToString(sealed), n.idempotencyKey,
		n.kind, n.settings, n.sources, n.backendID, n.templateID, n.templateName,
		prNumber, pr.URL, pr.State, pr.HeadSHA, pr.Fork,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("tasks: insert: %w", err)
	}
	return id, nil
}

// sharedBackend returns the open shared backend of the project repo for a
// new UI-only task, making one at head (the default branch's commit) when
// there is none, or when the one there is older and unused (contracts m3
// §5.2). The caller holds lockGenerations and the workspace row lock.
//
// ponytail: a shared backend with users is not updated to a newer base
// commit; a new one starts once its users are gone. Upgrade: update in place
// when no UI-only task is working (design §7.7).
func (s *Service) sharedBackend(ctx context.Context, tx pgx.Tx, workspaceID, projectID, slug, repo, branch, head string) (string, error) {
	var id, commit string
	err := tx.QueryRow(ctx,
		`SELECT id::text, commit_sha FROM tasks
		 WHERE workspace_id = $1 AND project_id = $2 AND repo = $3 AND kind = 'backend' AND desired = 'running' FOR UPDATE`,
		workspaceID, projectID, repo).Scan(&id, &commit)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return "", fmt.Errorf("tasks: load shared backend: %w", err)
	case commit == head:
		return id, nil
	default:
		users, err := countUsers(ctx, tx, id)
		if err != nil {
			return "", err
		}
		if users > 0 {
			return id, nil
		}
		if err := markDeleted(ctx, tx, id); err != nil {
			return "", err
		}
	}
	settings, sources, err := plan.Merge(s.opts.Instance)
	if err != nil {
		return "", err
	}
	return s.insertTask(ctx, tx, newTask{
		workspaceID: workspaceID, projectID: projectID, slug: slug, kind: runnerapi.KindBackend, title: "Shared backend",
		repo: repo, ref: branch, commit: head, settings: settings, sources: sources,
	})
}

// countUsers counts the UI-only tasks using a backend. Run it after the
// backend's row is locked, so it sees every user committed before.
func countUsers(ctx context.Context, tx pgx.Tx, backendID string) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM tasks ut WHERE `+backendUsers("$1"), backendID).Scan(&n); err != nil {
		return 0, fmt.Errorf("tasks: count backend users: %w", err)
	}
	return n, nil
}

// markDeleted sets a task desired deleted with a generation bump, closing it
// at once when no runner claimed it, and fails its push request, which no
// runner will run any more. The caller holds lockGenerations.
func markDeleted(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx,
		`UPDATE task_pushes SET status = 'failed', reason = 'error', detail = 'The task was deleted.', updated_at = now()
		 WHERE task_id = $1 AND status IN ('queued', 'running')`, id); err != nil {
		return fmt.Errorf("tasks: end push of deleted task: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET desired = 'deleted', generation = nextval('task_generation_seq'), updated_at = now(),
		        state = CASE WHEN runner_id IS NULL THEN 'closed' ELSE state END,
		        closed_at = CASE WHEN runner_id IS NULL THEN now() ELSE closed_at END
		 WHERE id = $1`, id); err != nil {
		return fmt.Errorf("tasks: delete: %w", err)
	}
	return nil
}

// releaseBackend deletes a shared backend that has no users left (contracts
// m3 §5.3). The caller holds lockGenerations, in the transaction that just
// took a user away.
func releaseBackend(ctx context.Context, tx pgx.Tx, backendID string) error {
	var desired string
	err := tx.QueryRow(ctx, `SELECT desired FROM tasks WHERE id = $1 FOR UPDATE`, backendID).Scan(&desired)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("tasks: lock backend: %w", err)
	}
	if desired != runnerapi.DesiredRunning {
		return nil
	}
	users, err := countUsers(ctx, tx, backendID)
	if err != nil || users > 0 {
		return err
	}
	return markDeleted(ctx, tx, backendID)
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
// claimed is closed at once. Repeating it is harmless. A UI-only task's
// shared backend goes with its last user; a backend with users is refused.
// A task with work never pushed is refused unless discard (contracts m5 §6).
func (s *Service) Delete(ctx context.Context, cur workspaces.Current, userID, id string, discard bool) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	var createdBy, backendID *string
	var desired, state, kind string
	var hasUnpushed bool
	err = tx.QueryRow(ctx,
		`SELECT t.created_by::text, t.desired, t.state, t.kind, t.backend_task_id::text, `+unpushed+` FROM tasks t
		 LEFT JOIN projects p ON p.id = t.project_id
		 WHERE `+visibleTask+` AND t.id = $4 FOR UPDATE OF t`,
		cur.ID, userID, cur.CanManage(), id).Scan(&createdBy, &desired, &state, &kind, &backendID, &hasUnpushed)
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
	if hasUnpushed && !discard {
		return errUnpushed
	}
	if kind == runnerapi.KindBackend {
		users, err := countUsers(ctx, tx, id)
		if err != nil {
			return err
		}
		if users > 0 {
			return ErrBackendInUse
		}
	}
	if err := markDeleted(ctx, tx, id); err != nil {
		return err
	}
	if backendID != nil {
		if err := releaseBackend(ctx, tx, *backendID); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit delete: %w", err)
	}
	return nil
}

// Open returns a link that signs the caller in to a ready preview for
// runnerapi.TicketTTL.
func (s *Service) Open(ctx context.Context, cur workspaces.Current, userID, id string, now time.Time) (string, error) {
	var state, desired, host, keyEnc, kind string
	var tmpl *string
	err := s.pool.QueryRow(ctx,
		`SELECT t.state, t.desired, t.preview_host, t.preview_key_enc, r.preview_url, t.kind FROM tasks t
		 LEFT JOIN projects p ON p.id = t.project_id
		 LEFT JOIN runners r ON r.id = t.runner_id
		 WHERE `+visibleTask+` AND t.id = $4`,
		cur.ID, userID, cur.CanManage(), id).Scan(&state, &desired, &host, &keyEnc, &tmpl, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("tasks: load for open: %w", err)
	}
	if kind == runnerapi.KindBackend || !openable(state) || desired != runnerapi.DesiredRunning || tmpl == nil || *tmpl == "" {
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
		`UPDATE tasks SET `+wakeTask+` WHERE project_id = $1 AND state <> 'closed'`,
		p.ID); err != nil {
		return fmt.Errorf("tasks: wake tasks: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit approve: %w", err)
	}
	return nil
}
