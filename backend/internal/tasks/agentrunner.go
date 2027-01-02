package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
)

// maxUsageCount bounds one usage count, far above what a runner counts
// between two reports, so the sums cannot overflow.
const maxUsageCount = 1_000_000_000_000

// eventClock bounds how far an event's time may be from the API's clock.
const eventClock = 24 * time.Hour

// fillAgents sets Task.Agent on the runner's tasks that have an agent
// (contracts §5): the key only while the task's creator may use it, and the
// queued and running messages, oldest first (none for a task desired
// deleted).
func (s *Service) fillAgents(ctx context.Context, runnerID string, list []runnerapi.Task) error {
	rows, err := s.pool.Query(ctx,
		`SELECT t.id::text, t.agent, t.agent_model, t.agent_session,
		        CASE WHEN k.provider = t.agent AND `+keyUsableByCreator+` THEN k.id::text END, k.version
		 FROM tasks t LEFT JOIN agent_keys k ON k.id = t.agent_key_id
		 WHERE t.runner_id = $1 AND t.state <> 'closed' AND t.agent <> ''`, runnerID)
	if err != nil {
		return fmt.Errorf("tasks: runner agents: %w", err)
	}
	agents := map[string]*runnerapi.AgentTask{}
	var ids []string
	var id string
	var keyID *string
	var version *int64
	a := runnerapi.AgentTask{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &a.Provider, &a.Model, &a.Session, &keyID, &version}, func() error {
		x := a
		x.Messages = []runnerapi.AgentMessage{}
		if keyID != nil && version != nil {
			x.Key = &runnerapi.AgentKeyRef{ID: *keyID, Version: *version}
		}
		agents[id] = &x
		ids = append(ids, id)
		return nil
	}); err != nil {
		return fmt.Errorf("tasks: scan runner agents: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err = s.pool.Query(ctx,
		`SELECT task_id::text, id, body, model, status, handover,
		        CASE WHEN status = 'running' THEN
		          (SELECT coalesce(max(e.idx) + 1, 0) FROM task_agent_events e WHERE e.message_id = x.id) ELSE 0 END
		 FROM (
		   SELECT m.*, row_number() OVER (PARTITION BY m.task_id ORDER BY m.id) AS n
		   FROM task_messages m JOIN tasks t ON t.id = m.task_id
		   WHERE m.task_id = ANY($1::uuid[]) AND m.status IN ('queued', 'running') AND t.desired = 'running') x
		 WHERE n <= $2 ORDER BY task_id, id`, ids, runnerapi.MaxQueuedMessages+1)
	if err != nil {
		return fmt.Errorf("tasks: runner messages: %w", err)
	}
	var m runnerapi.AgentMessage
	if _, err := pgx.ForEachRow(rows, []any{&id, &m.ID, &m.Body, &m.Model, &m.Status, &m.Handover, &m.Events}, func() error {
		agents[id].Messages = append(agents[id].Messages, m)
		return nil
	}); err != nil {
		return fmt.Errorf("tasks: scan runner messages: %w", err)
	}
	for i := range list {
		list[i].Agent = agents[list[i].ID]
	}
	return nil
}

// runnerTask loads the caller's task (ErrNotFound otherwise).
func runnerTask(ctx context.Context, q querier, c caller, taskID string) (desired, state string, keyID *string, err error) {
	err = q.QueryRow(ctx,
		`SELECT desired, state, agent_key_id::text FROM tasks WHERE id = $1 AND runner_id = $2`, taskID, c.ID,
	).Scan(&desired, &state, &keyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil, ErrNotFound
	}
	if err != nil {
		return "", "", nil, fmt.Errorf("tasks: load runner task: %w", err)
	}
	return desired, state, keyID, nil
}

// RunnerAgentKey hands the runner the task's key value and limits. The
// value is never logged.
func (s *Service) RunnerAgentKey(ctx context.Context, c caller, taskID string, req runnerapi.AgentKeyRequest) (runnerapi.AgentKeyResponse, error) {
	var none runnerapi.AgentKeyResponse
	if !users.ValidUUID(req.KeyID) {
		return none, badReport("key_id must be a key id")
	}
	desired, state, keyID, err := runnerTask(ctx, s.pool, c, taskID)
	if err != nil {
		return none, err
	}
	if desired != runnerapi.DesiredRunning || state == runnerapi.StateClosed || keyID == nil || !strings.EqualFold(*keyID, req.KeyID) {
		return none, errConflict{"the key is given only to a running task whose key it is"}
	}
	resp := runnerapi.AgentKeyResponse{KeyID: *keyID}
	var enc string
	var paused, usable bool
	err = s.pool.QueryRow(ctx,
		`SELECT k.version, k.provider, k.value_enc, k.paused_at IS NOT NULL, COALESCE(`+keyUsableByCreator+`, false),
		        COALESCE(k.max_task_tokens, 0), COALESCE(k.max_day_tokens, 0), COALESCE(k.max_rpm, 0), k.models,
		        COALESCE((SELECT sum(a.input_tokens + a.output_tokens) FROM agent_usage a WHERE a.key_id = k.id AND a.task_id = t.id), 0)::bigint,
		        `+usedToday+`
		 FROM tasks t JOIN agent_keys k ON k.id = t.agent_key_id AND k.workspace_id = t.workspace_id
		 WHERE t.id = $1`, taskID,
	).Scan(&resp.Version, &resp.Provider, &enc, &paused, &usable,
		&resp.Limits.TaskTokens, &resp.Limits.DayTokens, &resp.Limits.RequestsPerMinute, &resp.Limits.Models,
		&resp.UsedByTask, &resp.UsedToday)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, errConflict{"the task has no key"}
	}
	if err != nil {
		return none, fmt.Errorf("tasks: load agent key: %w", err)
	}
	if paused || !usable {
		return none, errConflict{"the key is paused or not allowed for the task"}
	}
	if resp.Limits.Models == nil {
		resp.Limits.Models = []string{}
	}
	value, err := s.previewKey(enc)
	if err != nil {
		return none, fmt.Errorf("tasks: agent key value: %w", err)
	}
	resp.Value = string(value)
	return resp, nil
}

// validateMessageReport checks a report's shape (400) and cuts its detail.
func validateMessageReport(rep *runnerapi.MessageReport, now time.Time) ([]string, error) {
	if !runnerapi.ValidMessageReport(*rep) {
		return nil, badReport("status, reason, session or the number of events is not valid")
	}
	bodies := make([]string, len(rep.Events))
	for i, e := range rep.Events {
		if !slices.Contains(coding.Kinds, e.Kind) {
			return nil, badReport("event kind %q is not known", cutBytes(e.Kind, 50))
		}
		if e.Index < 0 {
			return nil, badReport("event index must not be negative")
		}
		if hasNUL(e.Event) {
			return nil, badReport("event %d holds a NUL character", e.Index)
		}
		if d := e.At.Sub(now); d > eventClock || d < -eventClock {
			return nil, badReport("event time is more than 24 hours from the server's")
		}
		b, err := json.Marshal(e.Event)
		if err != nil {
			return nil, fmt.Errorf("tasks: encode agent event: %w", err)
		}
		if len(b) > runnerapi.MaxAgentEventBytes {
			return nil, badReport("event %d is larger than %d bytes", e.Index, runnerapi.MaxAgentEventBytes)
		}
		bodies[i] = string(b)
	}
	if strings.ContainsRune(rep.Detail, 0) {
		return nil, badReport("detail holds a NUL character")
	}
	rep.Detail = cutBytes(strings.ToValidUTF8(rep.Detail, "?"), maxDetail)
	return bodies, nil
}

// hasNUL reports a NUL in any text of e; Postgres refuses it in jsonb, so
// the report is refused with a 400 the runner drops, not a 500 it retries.
func hasNUL(e coding.Event) bool {
	for _, f := range []string{e.Text, e.Tool, e.ToolID, e.Input, e.Output, e.Path, e.Session, e.Model} {
		if strings.ContainsRune(f, 0) {
			return true
		}
	}
	return false
}

// ReportMessage stores a turn's events and moves its message on
// (contracts §5). A status the message cannot take is ignored.
func (s *Service) ReportMessage(ctx context.Context, c caller, taskID string, messageID int64, rep runnerapi.MessageReport) error {
	bodies, err := validateMessageReport(&rep, time.Now())
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin message report: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	var status string
	err = tx.QueryRow(ctx,
		`SELECT m.status FROM task_messages m JOIN tasks t ON t.id = m.task_id
		 WHERE m.id = $1 AND m.task_id = $2 AND t.runner_id = $3 FOR UPDATE OF m`,
		messageID, taskID, c.ID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load message: %w", err)
	}
	changed := false
	if len(rep.Events) > 0 {
		idx := make([]int32, len(rep.Events))
		at := make([]time.Time, len(rep.Events))
		kinds := make([]string, len(rep.Events))
		for i, e := range rep.Events {
			idx[i], at[i], kinds[i] = int32(min(e.Index, 1<<31-1)), e.At, e.Kind
		}
		tag, err := tx.Exec(ctx,
			`INSERT INTO task_agent_events (task_id, message_id, idx, at, kind, body)
			 SELECT $1, $2, i, a, k, b::jsonb FROM unnest($3::int[], $4::timestamptz[], $5::text[], $6::text[]) AS e(i, a, k, b)
			 ON CONFLICT (message_id, idx) DO NOTHING`,
			taskID, messageID, idx, at, kinds, bodies)
		if err != nil {
			return fmt.Errorf("tasks: save agent events: %w", err)
		}
		changed = tag.RowsAffected() > 0
	}
	if rep.Session != "" {
		if _, err := tx.Exec(ctx, `UPDATE tasks SET agent_session = $2 WHERE id = $1 AND agent_session <> $2`, taskID, rep.Session); err != nil {
			return fmt.Errorf("tasks: save session: %w", err)
		}
	}
	switch next := rep.Status; {
	case status == runnerapi.MessageQueued && next == runnerapi.MessageRunning:
		if _, err := tx.Exec(ctx, `UPDATE task_messages SET status = 'running', started_at = now() WHERE id = $1`, messageID); err != nil {
			return fmt.Errorf("tasks: message running: %w", err)
		}
		changed = true
	// A queued message fails without running when the runner cannot get
	// its key (contracts §6 step 2).
	case (status == runnerapi.MessageRunning && (next == runnerapi.MessageDone || next == runnerapi.MessageFailed)) ||
		(status == runnerapi.MessageQueued && next == runnerapi.MessageFailed):
		if _, err := tx.Exec(ctx,
			`UPDATE task_messages SET status = $2, reason = $3, detail = $4, finished_at = now() WHERE id = $1`,
			messageID, next, rep.Reason, rep.Detail); err != nil {
			return fmt.Errorf("tasks: message finished: %w", err)
		}
		changed = true
	}
	if changed {
		if _, err := tx.Exec(ctx, `UPDATE task_messages SET updated_at = now() WHERE id = $1`, messageID); err != nil {
			return fmt.Errorf("tasks: touch message: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit message report: %w", err)
	}
	return nil
}

// validateUsage checks a usage report's shape (400).
func validateUsage(rep runnerapi.UsageReport) error {
	if len(rep.Items) == 0 || len(rep.Items) > runnerapi.MaxUsageItems {
		return badReport("items must hold 1 to %d entries", runnerapi.MaxUsageItems)
	}
	for _, it := range rep.Items {
		switch {
		case !users.ValidUUID(it.KeyID):
			return badReport("key_id must be a key id")
		case it.MessageID <= 0:
			return badReport("message_id must be a message id")
		case !coding.ValidModel(it.Model):
			return badReport("model %q is not a model name", cutBytes(it.Model, 100))
		case it.Requests < 0 || it.InputTokens < 0 || it.OutputTokens < 0 ||
			it.Requests > maxUsageCount || it.InputTokens > maxUsageCount || it.OutputTokens > maxUsageCount:
			return badReport("counts must be between 0 and %d", int64(maxUsageCount))
		}
	}
	return nil
}

// ReportUsage adds the gateway's counts to agent_usage (contracts §5).
func (s *Service) ReportUsage(ctx context.Context, c caller, taskID string, rep runnerapi.UsageReport) error {
	if err := validateUsage(rep); err != nil {
		return err
	}
	if _, _, _, err := runnerTask(ctx, s.pool, c, taskID); err != nil {
		return err
	}
	n := len(rep.Items)
	keys, msgs, models := make([]string, n), make([]int64, n), make([]string, n)
	reqs, in, out := make([]int64, n), make([]int64, n), make([]int64, n)
	for i, it := range rep.Items {
		keys[i], msgs[i], models[i] = strings.ToLower(it.KeyID), it.MessageID, it.Model
		reqs[i], in[i], out[i] = it.Requests, it.InputTokens, it.OutputTokens
	}
	// Items whose key or message is gone (deleted since the turn) are
	// skipped: refusing the batch would block the task's other usage.
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO agent_usage (key_id, task_id, user_id, model, day, requests, input_tokens, output_tokens)
		 SELECT x.k, $1, m.user_id, x.mo, (now() AT TIME ZONE 'UTC')::date, sum(x.r), sum(x.i), sum(x.o)
		 FROM unnest($2::uuid[], $3::bigint[], $4::text[], $5::bigint[], $6::bigint[], $7::bigint[]) AS x(k, msg, mo, r, i, o)
		 JOIN task_messages m ON m.id = x.msg AND m.task_id = $1
		 JOIN agent_keys k ON k.id = x.k AND k.workspace_id = (SELECT workspace_id FROM tasks WHERE id = $1)
		 GROUP BY x.k, m.user_id, x.mo
		 ON CONFLICT (key_id, task_id, user_id, model, day) DO UPDATE SET
		   requests = agent_usage.requests + EXCLUDED.requests,
		   input_tokens = agent_usage.input_tokens + EXCLUDED.input_tokens,
		   output_tokens = agent_usage.output_tokens + EXCLUDED.output_tokens`,
		taskID, keys, msgs, models, reqs, in, out); err != nil {
		return fmt.Errorf("tasks: save usage: %w", err)
	}
	return nil
}

// HTTP handlers of the runner routes.

func (s *Service) handleRunnerAgentKey(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req runnerapi.AgentKeyRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	resp, err := s.RunnerAgentKey(r.Context(), runnerFrom(r.Context()), id, req)
	if err != nil {
		writeRunnerErr(w, err)
		return
	}
	writeBare(w, http.StatusOK, resp)
}

func (s *Service) handleRunnerMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	msg, err := strconv.ParseInt(chi.URLParam(r, "message"), 10, 64)
	if err != nil || msg <= 0 {
		writeRunnerErr(w, ErrNotFound)
		return
	}
	var rep runnerapi.MessageReport
	if !decodeStrict(w, r, &rep) {
		return
	}
	if err := s.ReportMessage(r.Context(), runnerFrom(r.Context()), id, msg, rep); err != nil {
		writeRunnerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRunnerUsage(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var rep runnerapi.UsageReport
	if !decodeStrict(w, r, &rep) {
		return
	}
	if err := s.ReportUsage(r.Context(), runnerFrom(r.Context()), id, rep); err != nil {
		writeRunnerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
