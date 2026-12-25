package tasks

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// apiError is a user-API error with its own status and message; with a
// field it is answered as a field error.
type apiError struct {
	status     int
	field, msg string
}

func (e apiError) Error() string { return "tasks: " + e.msg }

func fieldError(field, msg string) error {
	return apiError{status: http.StatusUnprocessableEntity, field: field, msg: msg}
}

// writeAPIError is the writeErr hook for apiError.
func writeAPIError(w http.ResponseWriter, err error) bool {
	var e apiError
	if !errors.As(err, &e) {
		return false
	}
	if e.field != "" {
		httputil.WriteFieldErrors(w, e.status, map[string]string{e.field: e.msg})
	} else {
		httputil.WriteError(w, e.status, e.msg)
	}
	return true
}

var (
	errKeyName     = apiError{status: http.StatusConflict, msg: "A key with this name exists."}
	errTooManyKeys = apiError{status: http.StatusConflict, msg: "At most 20 keys of each kind are allowed."}
)

// agentInfo is what the API says about each agent of plan.Agents: its
// name, the company whose API keys it uses, their prefix, and the sentence
// of a task that has no key for it.
var agentInfo = map[string]struct{ label, company, prefix, noKey string }{
	"claude": {"Claude Code", "Anthropic", "sk-ant-", "Choose a Claude API key, or add one in Settings → Coding agents."},
	"codex":  {"Codex", "OpenAI", "sk-", "Choose an OpenAI API key for Codex, or add one in Settings → Coding agents."},
}

// keyRefused is the provider's refusal of a key value.
func keyRefused(provider string) error {
	return apiError{status: http.StatusUnprocessableEntity, field: "value", msg: agentInfo[provider].company + " refused this key."}
}

// keyCheckFailed: the provider could not be asked about a key.
func keyCheckFailed(provider string) error {
	return apiError{status: http.StatusBadGateway, msg: "Could not reach " + agentInfo[provider].company + " to check the key. Try again."}
}

// Agent key bounds (contracts §4.1).
const (
	maxKeysPerScope = 20
	maxKeyTokens    = 1_000_000_000_000
	maxKeyRPM       = 10000
	maxKeyModels    = 20
	maxKeyProjects  = 100
	keyCheckTimeout = 10 * time.Second
)

// AgentKeyLimits are a key's limits; 0 or empty means none.
type AgentKeyLimits struct {
	TaskTokens        int64    `json:"task_tokens"`
	DayTokens         int64    `json:"day_tokens"`
	RequestsPerMinute int      `json:"requests_per_minute"`
	Models            []string `json:"models"`
}

// AgentKey is a model API key as the dashboard shows it; the value is never
// returned.
type AgentKey struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Provider  string         `json:"provider"`
	Scope     string         `json:"scope"` // workspace | personal
	Owner     *UserRef       `json:"owner"`
	Last4     string         `json:"last4"`
	Paused    bool           `json:"paused"`
	Limits    AgentKeyLimits `json:"limits"`
	Projects  []ProjectRef   `json:"projects"` // nil = every project
	UsedToday int64          `json:"used_today"`
	CanManage bool           `json:"can_manage"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// AgentKeyUsage is one row of a key's usage.
type AgentKeyUsage struct {
	Day          string     `json:"day"`
	Kind         string     `json:"kind"` // task | draft (a config draft, milestone 7)
	Task         *UsageTask `json:"task"` // nil for a draft or a task the caller may not see
	User         *UserRef   `json:"user"`
	Model        string     `json:"model"`
	Requests     int64      `json:"requests"`
	InputTokens  int64      `json:"input_tokens"`
	OutputTokens int64      `json:"output_tokens"`
	at           time.Time  // keyset: the day as a UTC instant
	id           string
}

// UsageTask names the task of a usage row.
type UsageTask struct {
	ID     string `json:"id"`
	Number int64  `json:"number"`
	Title  string `json:"title"`
}

// Key conditions. $1 workspace, $2 user (the caller).
const (
	// keyVisible: user $2 may see key k.
	keyVisible = `k.workspace_id = $1 AND (k.user_id IS NULL OR k.user_id = $2)`
	// usedToday: tokens of key k today (UTC).
	usedToday = `COALESCE((SELECT sum(a.input_tokens + a.output_tokens) FROM agent_usage a
		WHERE a.key_id = k.id AND a.day = (now() AT TIME ZONE 'UTC')::date), 0)::bigint`
)

const keyCols = `k.id::text, k.name, k.provider, k.user_id::text, u.login, k.last4, k.paused_at IS NOT NULL,
	COALESCE(k.max_task_tokens, 0), COALESCE(k.max_day_tokens, 0), COALESCE(k.max_rpm, 0), k.models,
	k.project_ids IS NOT NULL,
	(SELECT array_agg(p.slug ORDER BY p.slug) FROM projects p WHERE p.id = ANY(k.project_ids) AND ` + projects.Visible + `),
	(SELECT array_agg(p.name ORDER BY p.slug) FROM projects p WHERE p.id = ANY(k.project_ids) AND ` + projects.Visible + `),
	` + usedToday + `, k.created_at, k.updated_at`

const keyFrom = `FROM agent_keys k LEFT JOIN users u ON u.id = k.user_id`

func scanKey(row pgx.Row, cur workspaces.Current, userID string) (AgentKey, error) {
	var k AgentKey
	var owner, login *string
	var restricted bool
	var slugs, names []string
	if err := row.Scan(&k.ID, &k.Name, &k.Provider, &owner, &login, &k.Last4, &k.Paused,
		&k.Limits.TaskTokens, &k.Limits.DayTokens, &k.Limits.RequestsPerMinute, &k.Limits.Models,
		&restricted, &slugs, &names, &k.UsedToday, &k.CreatedAt, &k.UpdatedAt); err != nil {
		return k, err
	}
	k.Scope, k.CanManage = "workspace", cur.CanManage()
	if owner != nil {
		k.Scope, k.CanManage = "personal", *owner == userID
		if login != nil {
			k.Owner = &UserRef{Login: *login}
		}
	}
	if k.Limits.Models == nil {
		k.Limits.Models = []string{}
	}
	if restricted {
		k.Projects = make([]ProjectRef, len(slugs))
		for i := range slugs {
			k.Projects[i] = ProjectRef{Slug: slugs[i], Name: names[i]}
		}
	}
	return k, nil
}

// ListKeys returns one page of the keys the caller may see, newest first.
func (s *Service) ListKeys(ctx context.Context, cur workspaces.Current, userID string, p pagination.Params) (pagination.Page[AgentKey], error) {
	p.Limit = min(p.Limit, PageSize)
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[AgentKey]{
		Select:  `SELECT ` + keyCols + ` ` + keyFrom + ` WHERE ` + keyVisible,
		Args:    []any{cur.ID, userID},
		TimeCol: "k.created_at", IDCol: "k.id",
		Scan: func(r pgx.Rows) (AgentKey, error) { return scanKey(r, cur, userID) },
		Key:  func(k AgentKey) (time.Time, string) { return k.CreatedAt, k.ID },
	})
	if err != nil {
		return page, fmt.Errorf("tasks: list keys: %w", err)
	}
	return page, nil
}

// GetKey returns a key the caller may see.
func (s *Service) GetKey(ctx context.Context, cur workspaces.Current, userID, id string) (AgentKey, error) {
	k, err := scanKey(s.pool.QueryRow(ctx, `SELECT `+keyCols+` `+keyFrom+` WHERE `+keyVisible+` AND k.id = $3`,
		cur.ID, userID, id), cur, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return k, ErrNotFound
	}
	if err != nil {
		return k, fmt.Errorf("tasks: get key: %w", err)
	}
	return k, nil
}

// KeyInput is a validated POST /api/agent-keys body.
type KeyInput struct {
	Name, Provider string
	Workspace      bool // scope "workspace", else personal
	Value          string
	Limits         AgentKeyLimits
	Projects       []string // slugs; nil = every project
}

// keyValueProblem explains what is wrong with a key value; "" = fine.
func keyValueProblem(provider, v string) string {
	if len(v) < 20 || len(v) > 300 {
		return "Enter the key: 20 to 300 characters."
	}
	for i := 0; i < len(v); i++ {
		if v[i] <= ' ' || v[i] > '~' {
			return "The key has characters a key cannot have."
		}
	}
	a, ok := agentInfo[provider]
	if ok && !strings.HasPrefix(v, a.prefix) {
		return "An " + a.company + " API key starts with " + a.prefix + "."
	}
	// A longer prefix of another provider wins (sk-ant- is also sk-): the
	// value is never sent to the wrong company to check.
	for other, o := range agentInfo {
		if ok && other != provider && len(o.prefix) > len(a.prefix) && strings.HasPrefix(v, o.prefix) {
			return "This is an " + o.company + " key; choose " + o.label + "."
		}
	}
	return ""
}

// limitsProblems checks limits; it returns the field errors.
func limitsProblems(l AgentKeyLimits, fields map[string]string) {
	if l.TaskTokens < 0 || l.TaskTokens > maxKeyTokens {
		fields["limits.task_tokens"] = "Use 0 (no limit) up to 10^12 tokens."
	}
	if l.DayTokens < 0 || l.DayTokens > maxKeyTokens {
		fields["limits.day_tokens"] = "Use 0 (no limit) up to 10^12 tokens."
	}
	if l.RequestsPerMinute < 0 || l.RequestsPerMinute > maxKeyRPM {
		fields["limits.requests_per_minute"] = "Use 0 (no limit) up to 10000."
	}
	if len(l.Models) > maxKeyModels {
		fields["limits.models"] = "List at most 20 models."
		return
	}
	seen := map[string]bool{}
	for _, m := range l.Models {
		if !coding.ValidModel(m) || seen[m] {
			fields["limits.models"] = "List each model once, by its API name."
			return
		}
		seen[m] = true
	}
}

// keyNameProblem checks a trimmed key name.
func keyNameProblem(name string) string {
	if name == "" || utf8.RuneCountInString(name) > 100 || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return "Name is required (max 100 characters)."
	}
	return ""
}

// projectsProblem checks project slugs (nil = every project).
func projectsProblem(slugs []string) string {
	if slugs == nil {
		return ""
	}
	if len(slugs) == 0 || len(slugs) > maxKeyProjects {
		return "Choose 1 to 100 projects, or all."
	}
	for i, sl := range slugs {
		if !manifest.ValidSlug(sl) || slices.Contains(slugs[:i], sl) {
			return "Choose each project once."
		}
	}
	return ""
}

// projectIDs resolves slugs the caller can see; nil stays nil (every project).
func (s *Service) projectIDs(ctx context.Context, cur workspaces.Current, userID string, slugs []string) ([]string, error) {
	if slugs == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT p.id::text FROM projects p WHERE `+projects.Visible+` AND p.slug = ANY($3)`, cur.ID, userID, slugs)
	if err != nil {
		return nil, fmt.Errorf("tasks: key projects: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("tasks: scan key projects: %w", err)
	}
	if len(ids) != len(slugs) {
		return nil, fieldError("projects", "No such project.")
	}
	return ids, nil
}

// checkKey asks the provider whether value is a usable key.
func (s *Service) checkKey(ctx context.Context, provider, value string) error {
	a, ok := s.agents[provider]
	if !ok {
		return fieldError("provider", "Unknown provider.")
	}
	// Checked here too, so no caller sends a malformed or wrong-company value.
	if p := keyValueProblem(provider, value); p != "" {
		return fieldError("value", p)
	}
	ctx, cancel := context.WithTimeout(ctx, keyCheckTimeout)
	defer cancel()
	err := a.Check(ctx, value)
	switch {
	case errors.Is(err, coding.ErrKeyRefused):
		return keyRefused(provider)
	case err != nil:
		return keyCheckFailed(provider)
	}
	return nil
}

func (s *Service) sealKey(value string) (string, error) {
	sealed, err := s.vault.Encrypt([]byte(value))
	if err != nil {
		return "", fmt.Errorf("tasks: encrypt key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// CreateKey checks the key with its provider, then stores it encrypted.
func (s *Service) CreateKey(ctx context.Context, cur workspaces.Current, userID string, in KeyInput) (AgentKey, error) {
	if in.Workspace && !cur.CanManage() {
		return AgentKey{}, ErrForbidden
	}
	projectIDs, err := s.projectIDs(ctx, cur, userID, in.Projects)
	if err != nil {
		return AgentKey{}, err
	}
	if err := s.checkKey(ctx, in.Provider, in.Value); err != nil {
		return AgentKey{}, err
	}
	enc, err := s.sealKey(in.Value)
	if err != nil {
		return AgentKey{}, err
	}
	var owner *string
	if !in.Workspace {
		owner = &userID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AgentKey{}, fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// The workspace row lock serialises key creates, so the count holds.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM workspaces WHERE id = $1 FOR UPDATE`, cur.ID); err != nil {
		return AgentKey{}, fmt.Errorf("tasks: lock workspace: %w", err)
	}
	var count int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM agent_keys WHERE workspace_id = $1 AND user_id IS NOT DISTINCT FROM $2`, cur.ID, owner,
	).Scan(&count); err != nil {
		return AgentKey{}, fmt.Errorf("tasks: count keys: %w", err)
	}
	if count >= maxKeysPerScope {
		return AgentKey{}, errTooManyKeys
	}
	var id string
	err = tx.QueryRow(ctx,
		`INSERT INTO agent_keys (workspace_id, user_id, provider, name, value_enc, last4,
		                         max_task_tokens, max_day_tokens, max_rpm, models, project_ids, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7::bigint, 0), NULLIF($8::bigint, 0), NULLIF($9::int, 0), $10::text[], $11::uuid[], $12)
		 RETURNING id::text`,
		cur.ID, owner, in.Provider, in.Name, enc, in.Value[len(in.Value)-4:],
		in.Limits.TaskTokens, in.Limits.DayTokens, in.Limits.RequestsPerMinute, modelsOrEmpty(in.Limits.Models), projectIDs, userID,
	).Scan(&id)
	if db.IsUniqueViolation(err) {
		return AgentKey{}, errKeyName
	}
	if err != nil {
		return AgentKey{}, fmt.Errorf("tasks: insert key: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentKey{}, fmt.Errorf("tasks: commit key: %w", err)
	}
	return s.GetKey(ctx, cur, userID, id)
}

func modelsOrEmpty(m []string) []string {
	if m == nil {
		return []string{}
	}
	return m
}

// keyRow is what a key write needs to know about the key.
type keyRow struct {
	provider string
	owner    *string
}

// manageKey loads a key the caller may see (ErrNotFound) and may manage
// (ErrForbidden), locking it when q is a transaction.
func (s *Service) manageKey(ctx context.Context, q querier, cur workspaces.Current, userID, id string, lock bool) (keyRow, error) {
	var k keyRow
	sql := `SELECT k.provider, k.user_id::text FROM agent_keys k WHERE ` + keyVisible + ` AND k.id = $3`
	if lock {
		sql += ` FOR UPDATE`
	}
	err := q.QueryRow(ctx, sql, cur.ID, userID, id).Scan(&k.provider, &k.owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return k, ErrNotFound
	}
	if err != nil {
		return k, fmt.Errorf("tasks: load key: %w", err)
	}
	if (k.owner == nil && !cur.CanManage()) || (k.owner != nil && *k.owner != userID) {
		return k, ErrForbidden
	}
	return k, nil
}

// wakeKeyTasks bumps the generation of the key's open tasks, so their
// runners see the change at once. The caller holds lockGenerations.
func wakeKeyTasks(ctx context.Context, tx pgx.Tx, keyID string) error {
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET generation = nextval('task_generation_seq'), updated_at = now()
		 WHERE agent_key_id = $1 AND state <> 'closed'`, keyID); err != nil {
		return fmt.Errorf("tasks: wake key tasks: %w", err)
	}
	return nil
}

// KeyPatch is a validated PATCH body; nil fields stay as they are.
type KeyPatch struct {
	Name        *string
	Paused      *bool
	Limits      *AgentKeyLimits
	SetProjects bool
	Projects    []string // with SetProjects; nil = every project
}

// UpdateKey changes a key's name, pause, limits or projects.
func (s *Service) UpdateKey(ctx context.Context, cur workspaces.Current, userID, id string, in KeyPatch) (AgentKey, error) {
	var projectIDs []string
	if in.SetProjects {
		var err error
		if projectIDs, err = s.projectIDs(ctx, cur, userID, in.Projects); err != nil {
			return AgentKey{}, err
		}
	}
	err := s.inKeyTx(ctx, cur, userID, id, func(tx pgx.Tx, _ keyRow) (bool, error) {
		bumpVersion := in.Limits != nil || in.SetProjects
		var l AgentKeyLimits
		if in.Limits != nil {
			l = *in.Limits
		}
		_, err := tx.Exec(ctx,
			`UPDATE agent_keys SET
			   name = COALESCE($2::text, name),
			   paused_at = CASE WHEN $3::boolean IS NULL THEN paused_at WHEN $3 THEN COALESCE(paused_at, now()) ELSE NULL END,
			   max_task_tokens = CASE WHEN $4::boolean THEN NULLIF($5::bigint, 0) ELSE max_task_tokens END,
			   max_day_tokens = CASE WHEN $4 THEN NULLIF($6::bigint, 0) ELSE max_day_tokens END,
			   max_rpm = CASE WHEN $4 THEN NULLIF($7::int, 0) ELSE max_rpm END,
			   models = CASE WHEN $4 THEN $8::text[] ELSE models END,
			   project_ids = CASE WHEN $9::boolean THEN $10::uuid[] ELSE project_ids END,
			   version = version + CASE WHEN $11::boolean THEN 1 ELSE 0 END,
			   updated_at = now()
			 WHERE id = $1`,
			id, in.Name, in.Paused, in.Limits != nil, l.TaskTokens, l.DayTokens, l.RequestsPerMinute, modelsOrEmpty(l.Models),
			in.SetProjects, projectIDs, bumpVersion)
		if db.IsUniqueViolation(err) {
			return false, errKeyName
		}
		if err != nil {
			return false, fmt.Errorf("tasks: update key: %w", err)
		}
		return bumpVersion || in.Paused != nil, nil
	})
	if err != nil {
		return AgentKey{}, err
	}
	return s.GetKey(ctx, cur, userID, id)
}

// ReplaceKey checks a new value with the provider and stores it.
func (s *Service) ReplaceKey(ctx context.Context, cur workspaces.Current, userID, id, value string) (AgentKey, error) {
	k, err := s.manageKey(ctx, s.pool, cur, userID, id, false)
	if err != nil {
		return AgentKey{}, err
	}
	if err := s.checkKey(ctx, k.provider, value); err != nil {
		return AgentKey{}, err
	}
	enc, err := s.sealKey(value)
	if err != nil {
		return AgentKey{}, err
	}
	err = s.inKeyTx(ctx, cur, userID, id, func(tx pgx.Tx, _ keyRow) (bool, error) {
		if _, err := tx.Exec(ctx,
			`UPDATE agent_keys SET value_enc = $2, last4 = $3, version = version + 1, updated_at = now() WHERE id = $1`,
			id, enc, value[len(value)-4:]); err != nil {
			return false, fmt.Errorf("tasks: replace key: %w", err)
		}
		return true, nil
	})
	if err != nil {
		return AgentKey{}, err
	}
	return s.GetKey(ctx, cur, userID, id)
}

// DeleteKey removes a key; its tasks are woken and then need another key.
func (s *Service) DeleteKey(ctx context.Context, cur workspaces.Current, userID, id string) error {
	return s.inKeyTx(ctx, cur, userID, id, func(tx pgx.Tx, _ keyRow) (bool, error) {
		if err := wakeKeyTasks(ctx, tx, id); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM agent_keys WHERE id = $1`, id); err != nil {
			return false, fmt.Errorf("tasks: delete key: %w", err)
		}
		return false, nil
	})
}

// inKeyTx runs change on a key the caller manages, under lockGenerations,
// and wakes the key's tasks when change says so.
func (s *Service) inKeyTx(ctx context.Context, cur workspaces.Current, userID, id string, change func(pgx.Tx, keyRow) (bool, error)) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	k, err := s.manageKey(ctx, tx, cur, userID, id, true)
	if err != nil {
		return err
	}
	wake, err := change(tx, k)
	if err != nil {
		return err
	}
	if wake {
		if err := wakeKeyTasks(ctx, tx, id); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit key: %w", err)
	}
	return nil
}

// KeyUsage returns one page of a managed key's usage, newest day first.
func (s *Service) KeyUsage(ctx context.Context, cur workspaces.Current, userID, id string, p pagination.Params) (pagination.Page[AgentKeyUsage], error) {
	if _, err := s.manageKey(ctx, s.pool, cur, userID, id, false); err != nil {
		return pagination.Page[AgentKeyUsage]{}, err
	}
	p.Limit = min(p.Limit, PageSize)
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[AgentKeyUsage]{
		Select: `SELECT au.id::text, to_char(au.day, 'YYYY-MM-DD'), au.day::timestamp AT TIME ZONE 'UTC',
		                t.id::text, t.number, t.title, COALESCE(` + visibleTask + `, false),
		                u.login, au.model, au.requests, au.input_tokens, au.output_tokens
		         FROM agent_usage au
		         LEFT JOIN tasks t ON t.id = au.task_id
		         LEFT JOIN projects p ON p.id = t.project_id
		         LEFT JOIN users u ON u.id = au.user_id
		         WHERE au.key_id = $4`,
		Args:    []any{cur.ID, userID, cur.CanManage(), id},
		TimeCol: "(au.day::timestamp AT TIME ZONE 'UTC')", IDCol: "au.id", IDCast: "bigint",
		Scan: func(r pgx.Rows) (AgentKeyUsage, error) {
			var u AgentKeyUsage
			var taskID, title *string
			var number *int64
			var visible bool
			var login *string
			if err := r.Scan(&u.id, &u.Day, &u.at, &taskID, &number, &title, &visible,
				&login, &u.Model, &u.Requests, &u.InputTokens, &u.OutputTokens); err != nil {
				return u, err
			}
			// task_id NULL is a config draft (017_tasks_m7.sql).
			u.Kind = "draft"
			if taskID != nil {
				u.Kind = "task"
				if visible {
					u.Task = &UsageTask{ID: *taskID, Number: *number, Title: *title}
				}
			}
			if login != nil {
				u.User = &UserRef{Login: *login}
			}
			return u, nil
		},
		Key: func(u AgentKeyUsage) (time.Time, string) { return u.at, u.id },
	})
	if err != nil {
		return page, fmt.Errorf("tasks: key usage: %w", err)
	}
	return page, nil
}

// HTTP handlers.

func (s *Service) agentKeyRoutes(r chi.Router) {
	r.Get("/", s.handleListKeys)
	r.Post("/", s.handleCreateKey)
	r.Patch("/{id}", s.handlePatchKey)
	r.Put("/{id}/value", s.handleReplaceKey)
	r.Delete("/{id}", s.handleDeleteKey)
	r.Get("/{id}/usage", s.handleKeyUsage)
}

func (s *Service) handleListKeys(w http.ResponseWriter, r *http.Request) {
	p, ok := httputil.PageParams(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	page, err := s.ListKeys(r.Context(), cur, uid(r), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": page.Items, "next_cursor": page.NextCursor})
}

func (s *Service) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string          `json:"name"`
		Provider string          `json:"provider"`
		Scope    string          `json:"scope"`
		Value    string          `json:"value"`
		Limits   *AgentKeyLimits `json:"limits"`
		Projects []string        `json:"projects"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	in := KeyInput{Name: strings.TrimSpace(req.Name), Provider: req.Provider, Workspace: req.Scope == "workspace",
		Value: req.Value, Projects: req.Projects}
	fields := map[string]string{}
	if msg := keyNameProblem(in.Name); msg != "" {
		fields["name"] = msg
	}
	if _, ok := s.agents[req.Provider]; !ok {
		fields["provider"] = "Choose a provider."
	}
	if req.Scope != "workspace" && req.Scope != "personal" {
		fields["scope"] = "Choose workspace or personal."
	}
	if msg := keyValueProblem(req.Provider, req.Value); msg != "" {
		fields["value"] = msg
	}
	if req.Limits != nil {
		in.Limits = *req.Limits
		limitsProblems(in.Limits, fields)
	}
	if msg := projectsProblem(req.Projects); msg != "" {
		fields["projects"] = msg
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	k, err := s.CreateKey(r.Context(), cur, uid(r), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, k)
}

// keyPatchRequest is the PATCH body. Projects stays raw so that an absent
// field (keep) differs from null (every project).
type keyPatchRequest struct {
	Name     *string         `json:"name"`
	Paused   *bool           `json:"paused"`
	Limits   *AgentKeyLimits `json:"limits"`
	Projects json.RawMessage `json:"projects"`
}

// parseKeyPatch validates a PATCH body; it returns the field errors.
func parseKeyPatch(req keyPatchRequest) (KeyPatch, map[string]string) {
	in := KeyPatch{Paused: req.Paused, Limits: req.Limits}
	fields := map[string]string{}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		in.Name = &name
		if msg := keyNameProblem(name); msg != "" {
			fields["name"] = msg
		}
	}
	if req.Limits != nil {
		limitsProblems(*req.Limits, fields)
	}
	if req.Projects != nil {
		in.SetProjects = true
		if err := json.Unmarshal(req.Projects, &in.Projects); err != nil {
			fields["projects"] = "Choose 1 to 100 projects, or all."
		} else if msg := projectsProblem(in.Projects); msg != "" {
			fields["projects"] = msg
		}
	}
	return in, fields
}

func (s *Service) handlePatchKey(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req keyPatchRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	in, fields := parseKeyPatch(req)
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	k, err := s.UpdateKey(r.Context(), cur, uid(r), id, in)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, k)
}

func (s *Service) handleReplaceKey(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Value string `json:"value"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	k, err := s.ReplaceKey(r.Context(), workspaces.FromContext(r.Context()), uid(r), id, req.Value)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, k)
}

func (s *Service) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	if err := s.DeleteKey(r.Context(), workspaces.FromContext(r.Context()), uid(r), id); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleKeyUsage(w http.ResponseWriter, r *http.Request) {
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
	page, err := s.KeyUsage(r.Context(), cur, uid(r), id, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": page.Items, "next_cursor": page.NextCursor})
}
