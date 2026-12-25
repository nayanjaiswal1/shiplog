package tasks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

var (
	errTaskDeleting = apiError{status: http.StatusConflict, msg: "The task is being deleted."}
	// errAgentBusy (milestone 6): an agent switch waits for the current
	// agent's messages.
	errAgentBusy = errors.New("tasks: agent busy")
	errNoAgent   = apiError{status: http.StatusConflict, msg: "A shared backend has no coding agent."}
	errQueueFull = apiError{status: http.StatusConflict, msg: fmt.Sprintf("At most %d messages can wait.", runnerapi.MaxQueuedMessages)}
	errNoKey     = fieldError("key", "Choose a key you may use for this project.")
)

// TaskAgentKey names the key a task's agent uses.
type TaskAgentKey struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Last4 string `json:"last4"`
	Scope string `json:"scope"` // workspace | personal
}

// TaskAgent is TaskDetail.agent; status is computed on read.
type TaskAgent struct {
	Provider   string        `json:"provider"`
	Model      string        `json:"model"`
	Key        *TaskAgentKey `json:"key"`
	Status     string        `json:"status"` // idle | working | needs_you
	NeedsYou   string        `json:"needs_you"`
	HasSession bool          `json:"has_session"`
}

// TaskMessage is a message as the dashboard shows it.
type TaskMessage struct {
	ID         int64      `json:"id"`
	Body       string     `json:"body"`
	Model      string     `json:"model"`
	Status     string     `json:"status"`
	Reason     string     `json:"reason"`
	Detail     string     `json:"detail"`
	Agent      string     `json:"agent"` // the provider that ran or will run it; "" before milestone 6
	User       *UserRef   `json:"user"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

const messageCols = `m.id, m.body, m.model, m.status, m.reason, m.detail, m.agent, u.login, m.created_at, m.started_at, m.finished_at, m.updated_at`

const messageFrom = `FROM task_messages m LEFT JOIN users u ON u.id = m.user_id`

func scanMessage(row pgx.Row) (TaskMessage, error) {
	var m TaskMessage
	var login *string
	if err := row.Scan(&m.ID, &m.Body, &m.Model, &m.Status, &m.Reason, &m.Detail, &m.Agent, &login,
		&m.CreatedAt, &m.StartedAt, &m.FinishedAt, &m.UpdatedAt); err != nil {
		return m, err
	}
	if login != nil {
		m.User = &UserRef{Login: *login}
	}
	return m, nil
}

// keyUsableBy is "key k may be used by user <who> in project <project>"
// (contracts §4.1); the caller fills both placeholders.
func keyUsableBy(who, project string) string {
	return `k.paused_at IS NULL AND (k.user_id IS NULL OR k.user_id = ` + who +
		`) AND (k.project_ids IS NULL OR ` + project + ` = ANY(k.project_ids))`
}

// keyUsableByCreator: the runner's and the status's stand-in for "who sent
// the message" (contracts §5).
//
// ponytail: the creator stands in for the sender, so an owner's personal key
// on someone else's task is not handed out; track the sender per message if
// that matters.
var keyUsableByCreator = keyUsableBy("t.created_by", "t.project_id")

// chosenKey is the key a message runs with and the task model it implies.
type chosenKey struct {
	id    *string
	model string
}

// chooseKey picks the key for a new message (contracts §4.2): the requested
// one (it must be usable, else errNoKey), else the task's current key, the
// caller's oldest personal key, the oldest workspace key, else none. When the
// key limits models and neither the message nor the task names one of them,
// the task's model becomes the key's first.
func chooseKey(ctx context.Context, tx pgx.Tx, workspaceID, userID string, projectID *string, agent, requested, current, msgModel, taskModel string) (chosenKey, error) {
	out := chosenKey{model: taskModel}
	if msgModel != "" {
		out.model = msgModel
	}
	var id string
	var models []string
	err := tx.QueryRow(ctx,
		`SELECT k.id::text, k.models FROM agent_keys k
		 WHERE k.workspace_id = $1 AND k.provider = $5 AND `+keyUsableBy("$2::uuid", "$3::uuid")+`
		   AND ($4 = '' OR k.id::text = $4)
		 ORDER BY (k.id::text = $6) DESC, (k.user_id IS NOT NULL) DESC, k.created_at, k.id LIMIT 1`,
		workspaceID, userID, projectID, requested, agent, current).Scan(&id, &models)
	if errors.Is(err, pgx.ErrNoRows) {
		if requested != "" {
			return out, errNoKey
		}
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("tasks: choose key: %w", err)
	}
	out.id = &id
	if len(models) > 0 && msgModel == "" && !slices.Contains(models, taskModel) {
		out.model = models[0]
	}
	return out, nil
}

// MessageInput is a validated message body.
type MessageInput struct {
	Body  string
	Model string // "" = the task's
	Key   string // key id, "" = choose
	// Agent (milestone 6) is one of plan.Agents, "" = the task's. On a
	// task with another agent it switches agent (contracts m6 §3.3).
	Agent string
}

// messageProblems validates a message; it returns the field errors.
func messageProblems(in MessageInput, bodyField string, fields map[string]string) {
	if in.Body == "" || len(in.Body) > coding.MaxPrompt || !utf8.ValidString(in.Body) || strings.ContainsRune(in.Body, 0) {
		fields[bodyField] = fmt.Sprintf("Write 1 to %d bytes of text.", coding.MaxPrompt)
	}
	if in.Model != "" && !coding.ValidModel(in.Model) {
		fields["model"] = "Use the model's API name."
	}
	if in.Key != "" && !users.ValidUUID(in.Key) {
		fields["key"] = "Choose a key."
	}
	if in.Agent != "" && !slices.Contains(plan.Agents, in.Agent) {
		fields["agent"] = "Choose " + strings.Join(plan.Agents, " or ") + "."
	}
}

// startAgent sets the task's agent, model and key and queues the message
// with handover, in the caller's transaction. agent is the task's
// settings.agent. It returns the message id. With wake it bumps the task's
// generation; the caller then holds lockGenerations.
func startAgent(ctx context.Context, tx pgx.Tx, workspaceID, userID, taskID string, projectID *string, agent, current, taskModel string, in MessageInput, handover string, wake bool) (int64, error) {
	k, err := chooseKey(ctx, tx, workspaceID, userID, projectID, agent, strings.ToLower(in.Key), current, in.Model, taskModel)
	if err != nil {
		return 0, err
	}
	sql := `UPDATE tasks SET agent = $2, agent_model = $3, agent_key_id = $4, updated_at = now()`
	if wake {
		sql += `, generation = nextval('task_generation_seq')`
	}
	if _, err := tx.Exec(ctx, sql+` WHERE id = $1`, taskID, agent, k.model, k.id); err != nil {
		return 0, fmt.Errorf("tasks: set agent: %w", err)
	}
	var id int64
	if err := tx.QueryRow(ctx,
		`INSERT INTO task_messages (task_id, user_id, body, model, agent, handover) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		taskID, userID, in.Body, in.Model, agent, handover).Scan(&id); err != nil {
		return 0, fmt.Errorf("tasks: insert message: %w", err)
	}
	return id, nil
}

// taskAgent computes TaskDetail.agent for a task the caller can see; nil
// when the task has no agent.
func (s *Service) taskAgent(ctx context.Context, taskID string) (*TaskAgent, error) {
	var a TaskAgent
	var keyID, keyName, keyLast4, lastStatus, lastReason, lastDetail *string
	var keyWorkspace, keyPaused, keyUsable *bool
	var open bool
	err := s.pool.QueryRow(ctx,
		`SELECT t.agent, t.agent_model, t.agent_session <> '',
		        k.id::text, k.name, k.last4, k.user_id IS NULL, k.paused_at IS NOT NULL, `+keyUsableByCreator+`,
		        lm.status, lm.reason, lm.detail,
		        EXISTS (SELECT 1 FROM task_messages om WHERE om.task_id = t.id AND om.status IN ('queued', 'running'))
		 FROM tasks t
		 LEFT JOIN agent_keys k ON k.id = t.agent_key_id
		 LEFT JOIN LATERAL (SELECT status, reason, detail FROM task_messages WHERE task_id = t.id ORDER BY id DESC LIMIT 1) lm ON true
		 WHERE t.id = $1`, taskID).Scan(&a.Provider, &a.Model, &a.HasSession,
		&keyID, &keyName, &keyLast4, &keyWorkspace, &keyPaused, &keyUsable, &lastStatus, &lastReason, &lastDetail, &open)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("tasks: task agent: %w", err)
	}
	if a.Provider == "" {
		return nil, nil
	}
	if keyID != nil {
		a.Key = &TaskAgentKey{ID: *keyID, Name: *keyName, Last4: *keyLast4, Scope: "personal"}
		if *keyWorkspace {
			a.Key.Scope = "workspace"
		}
	}
	switch {
	case a.Key == nil:
		a.NeedsYou = agentInfo[a.Provider].noKey
	case *keyPaused:
		a.NeedsYou = "The key " + a.Key.Name + " is paused."
	case keyUsable == nil || !*keyUsable:
		a.NeedsYou = "The key " + a.Key.Name + " is not allowed for this project."
	case lastStatus != nil && *lastStatus == runnerapi.MessageFailed && (*lastReason == runnerapi.ReasonLimit || *lastReason == runnerapi.ReasonKey):
		a.NeedsYou = *lastDetail
	}
	switch {
	case a.NeedsYou != "":
		a.Status = "needs_you"
	case open:
		a.Status = "working"
	default:
		a.Status = "idle"
	}
	return &a, nil
}

// taskRow is what message writes need to know about a visible task.
type taskRow struct {
	createdBy, projectID, keyID *string
	desired, state, model, kind string
	agent                       string // settings.agent; plan.Agents[0] for rows from before milestone 4
	running                     string // tasks.agent: the agent that ran it so far, "" = none yet
}

// loadTask loads a task the caller can see (ErrNotFound) and locks it when
// q is a transaction.
func loadTask(ctx context.Context, q querier, cur workspaces.Current, userID, id string, lock bool) (taskRow, error) {
	var t taskRow
	sql := `SELECT t.created_by::text, t.project_id::text, t.agent_key_id::text, t.desired, t.state, t.agent_model, t.kind,
		       COALESCE(t.settings->>'agent', '` + plan.Agents[0] + `'), t.agent
		FROM tasks t LEFT JOIN projects p ON p.id = t.project_id
		WHERE ` + visibleTask + ` AND t.id = $4`
	if lock {
		sql += ` FOR UPDATE OF t`
	}
	err := q.QueryRow(ctx, sql, cur.ID, userID, cur.CanManage(), id).Scan(
		&t.createdBy, &t.projectID, &t.keyID, &t.desired, &t.state, &t.model, &t.kind, &t.agent, &t.running)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, fmt.Errorf("tasks: load task: %w", err)
	}
	return t, nil
}

// canMessage: the task's creator, or an owner or admin (the task is visible).
// A shared backend runs no agent, so nobody messages it.
func canMessage(cur workspaces.Current, userID, kind string, createdBy *string) bool {
	return kind == runnerapi.KindTask && (cur.CanManage() || (createdBy != nil && *createdBy == userID))
}

// messageable refuses a shared backend before the permission check, so an
// admin gets the reason rather than a bare 403.
func messageable(cur workspaces.Current, userID string, t taskRow) error {
	if t.kind == runnerapi.KindBackend {
		return errNoAgent
	}
	if !canMessage(cur, userID, t.kind, t.createdBy) {
		return ErrForbidden
	}
	return nil
}

// ListMessages returns one page of a visible task's messages, newest first.
func (s *Service) ListMessages(ctx context.Context, cur workspaces.Current, userID, id string, p pagination.Params) (pagination.Page[TaskMessage], error) {
	if _, err := loadTask(ctx, s.pool, cur, userID, id, false); err != nil {
		return pagination.Page[TaskMessage]{}, err
	}
	p.Limit = min(p.Limit, PageSize)
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[TaskMessage]{
		Select:  `SELECT ` + messageCols + ` ` + messageFrom + ` WHERE m.task_id = $1`,
		Args:    []any{id},
		TimeCol: "m.created_at", IDCol: "m.id", IDCast: "bigint",
		Scan: func(r pgx.Rows) (TaskMessage, error) { return scanMessage(r) },
		Key:  func(m TaskMessage) (time.Time, string) { return m.CreatedAt, fmt.Sprint(m.ID) },
	})
	if err != nil {
		return page, fmt.Errorf("tasks: list messages: %w", err)
	}
	return page, nil
}

// SendMessage queues a message for the task's agent and wakes its runner.
func (s *Service) SendMessage(ctx context.Context, cur workspaces.Current, userID, id string, in MessageInput) (TaskMessage, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TaskMessage{}, fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return TaskMessage{}, err
	}
	t, err := loadTask(ctx, tx, cur, userID, id, true)
	if err != nil {
		return TaskMessage{}, err
	}
	if err := messageable(cur, userID, t); err != nil {
		return TaskMessage{}, err
	}
	if t.desired == runnerapi.DesiredDeleted || t.state == runnerapi.StateClosed {
		return TaskMessage{}, errTaskDeleting
	}
	var queued int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM task_messages WHERE task_id = $1 AND status = 'queued'`, id).Scan(&queued); err != nil {
		return TaskMessage{}, fmt.Errorf("tasks: count queued: %w", err)
	}
	if queued >= runnerapi.MaxQueuedMessages {
		return TaskMessage{}, errQueueFull
	}
	current, model, handover := "", t.model, ""
	if t.keyID != nil {
		current = *t.keyID
	}
	if in.Agent != "" && in.Agent != t.agent {
		if handover, err = switchAgent(ctx, tx, id, t.running, in.Agent); err != nil {
			return TaskMessage{}, err
		}
		t.agent, current, model = in.Agent, "", ""
	}
	msgID, err := startAgent(ctx, tx, cur.ID, userID, id, t.projectID, t.agent, current, model, in, handover, true)
	if err != nil {
		return TaskMessage{}, err
	}
	m, err := scanMessage(tx.QueryRow(ctx, `SELECT `+messageCols+` `+messageFrom+` WHERE m.id = $1`, msgID))
	if err != nil {
		return TaskMessage{}, fmt.Errorf("tasks: read message: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return TaskMessage{}, fmt.Errorf("tasks: commit message: %w", err)
	}
	return m, nil
}

// Stop ends the task's running turn and drops its queued messages; the
// runner kills the turn on its next poll. Repeating it is harmless.
func (s *Service) Stop(ctx context.Context, cur workspaces.Current, userID, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	t, err := loadTask(ctx, tx, cur, userID, id, true)
	if err != nil {
		return err
	}
	if err := messageable(cur, userID, t); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE task_messages SET status = 'stopped', finished_at = now(), updated_at = now()
		 WHERE task_id = $1 AND status IN ('queued', 'running')`, id); err != nil {
		return fmt.Errorf("tasks: stop messages: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET generation = nextval('task_generation_seq'), updated_at = now() WHERE id = $1 AND state <> 'closed'`, id); err != nil {
		return fmt.Errorf("tasks: wake stopped task: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit stop: %w", err)
	}
	return nil
}

// HTTP handlers.

func (s *Service) handleListMessages(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	p, ok := httputil.PageParams(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	page, err := s.ListMessages(r.Context(), cur, uid(r), id, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": page.Items, "next_cursor": page.NextCursor})
}

func (s *Service) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Body  string `json:"body"`
		Model string `json:"model"`
		Key   string `json:"key"`
		Agent string `json:"agent"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	in := MessageInput{Body: req.Body, Model: req.Model, Key: req.Key, Agent: req.Agent}
	fields := map[string]string{}
	messageProblems(in, "body", fields)
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	m, err := s.SendMessage(r.Context(), cur, uid(r), id, in)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, m)
}

func (s *Service) handleStop(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.Stop(r.Context(), cur, uid(r), id); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
