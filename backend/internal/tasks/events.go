package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// TaskAgentEvent is the SSE "agent" event: a stored coding.Event and its ids.
type TaskAgentEvent struct {
	ID        int64     `json:"id"`
	MessageID int64     `json:"message_id"`
	At        time.Time `json:"at"`
	coding.Event
}

// Stream bounds and timing; variables so tests need not wait.
var (
	streamEvery      = time.Second
	streamPing       = 20 * time.Second
	streamBatch      = 200
	streamMessages   = 10
	streamWriteLimit = 30 * time.Second
)

// sse writes server-sent events; a false return means the client is gone.
type sse struct {
	w     io.Writer
	flush func() error
	// deadline extends the write deadline before each write.
	deadline func()
}

func (o sse) send(event, id string, data any) bool {
	b, err := json.Marshal(data)
	if err != nil {
		slog.Error("tasks: encode stream event", "error", err)
		return true
	}
	o.deadline()
	head := "event: " + event + "\n"
	if id != "" {
		head += "id: " + id + "\n"
	}
	if _, err := fmt.Fprintf(o.w, "%sdata: %s\n\n", head, b); err != nil {
		return false
	}
	return o.flush() == nil
}

func (o sse) ping() bool {
	o.deadline()
	if _, err := io.WriteString(o.w, ": ping\n\n"); err != nil {
		return false
	}
	return o.flush() == nil
}

// streamState is where a stream stands.
type streamState struct {
	lastEvent int64 // id of the last agent event sent
	// Messages older than fromMsg (the task's 10th newest at start) are not
	// sent, nor their events unless the client resumes with Last-Event-ID.
	fromMsg, eventsFromMsg int64
	// sent is the updated_at of each message as last sent.
	sent        map[int64]time.Time
	lastUpdated time.Time
}

// streamVisible re-checks, with the caller's current membership and role,
// that the task is visible; it answers whether it is closed.
func (s *Service) streamVisible(ctx context.Context, workspaceID, userID, id string) (visible, closed bool, err error) {
	var role string
	err = s.pool.QueryRow(ctx, `SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`,
		workspaceID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("tasks: stream membership: %w", err)
	}
	cur := workspaces.Current{ID: workspaceID, Role: role}
	var state string
	err = s.pool.QueryRow(ctx,
		`SELECT t.state FROM tasks t LEFT JOIN projects p ON p.id = t.project_id WHERE `+visibleTask+` AND t.id = $4`,
		cur.ID, userID, cur.CanManage(), id).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("tasks: stream visibility: %w", err)
	}
	return true, state == runnerapi.StateClosed, nil
}

// streamStart finds the start point: after lastEventID when given, else the
// events of the task's last messages.
func (s *Service) streamStart(ctx context.Context, id string, lastEventID int64) (*streamState, error) {
	st := &streamState{lastEvent: lastEventID, sent: map[int64]time.Time{}}
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(min(id), 0) FROM (SELECT id FROM task_messages WHERE task_id = $1 ORDER BY id DESC LIMIT $2) m`,
		id, streamMessages).Scan(&st.fromMsg)
	if err != nil {
		return nil, fmt.Errorf("tasks: stream start: %w", err)
	}
	if lastEventID == 0 {
		st.eventsFromMsg = st.fromMsg
	}
	return st, nil
}

// streamSend sends what changed since st: new events in id order, then
// messages updated since the last ones sent.
//
// ponytail: ids and updated_at are read in commit order only roughly: an
// event row committed after a higher id was sent is missed by this stream
// (one runner reports one message at a time, so this needs two concurrent
// reports of one task). LISTEN/NOTIFY with a per-task sequence closes it.
func (s *Service) streamSend(ctx context.Context, out sse, id string, st *streamState) (bool, error) {
	for {
		rows, err := s.pool.Query(ctx,
			`SELECT id, message_id, at, body FROM task_agent_events
			 WHERE task_id = $1 AND id > $2 AND message_id >= $3 ORDER BY id LIMIT $4`,
			id, st.lastEvent, st.eventsFromMsg, streamBatch)
		if err != nil {
			return false, fmt.Errorf("tasks: stream events: %w", err)
		}
		events, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TaskAgentEvent, error) {
			var e TaskAgentEvent
			return e, r.Scan(&e.ID, &e.MessageID, &e.At, &e.Event)
		})
		if err != nil {
			return false, fmt.Errorf("tasks: scan stream events: %w", err)
		}
		for _, e := range events {
			if !out.send("agent", strconv.FormatInt(e.ID, 10), e) {
				return false, nil
			}
			st.lastEvent = e.ID
		}
		if len(events) < streamBatch {
			break
		}
	}
	// A message committed a moment after a later updated_at was sent still
	// falls inside the window; sent skips what the client already has.
	rows, err := s.pool.Query(ctx,
		`SELECT * FROM (
		   SELECT `+messageCols+` `+messageFrom+`
		   WHERE m.task_id = $1 AND m.id >= $2 AND m.updated_at > $3::timestamptz - interval '5 seconds'
		   ORDER BY m.updated_at DESC, m.id DESC LIMIT $4) x ORDER BY id`,
		id, st.fromMsg, st.lastUpdated, streamBatch)
	if err != nil {
		return false, fmt.Errorf("tasks: stream messages: %w", err)
	}
	msgs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TaskMessage, error) { return scanMessage(r) })
	if err != nil {
		return false, fmt.Errorf("tasks: scan stream messages: %w", err)
	}
	for _, m := range msgs {
		if at, ok := st.sent[m.ID]; ok && at.Equal(m.UpdatedAt) {
			continue
		}
		if !out.send("message", "", m) {
			return false, nil
		}
		st.sent[m.ID] = m.UpdatedAt
		if m.UpdatedAt.After(st.lastUpdated) {
			st.lastUpdated = m.UpdatedAt
		}
	}
	return true, nil
}

// stream serves the task's agent events until the client leaves, the task
// closes (an "end" event) or the caller can no longer see it.
func (s *Service) stream(ctx context.Context, out sse, workspaceID, userID, id string, lastEventID int64) error {
	st, err := s.streamStart(ctx, id, lastEventID)
	if err != nil {
		return err
	}
	tick := time.NewTicker(streamEvery)
	defer tick.Stop()
	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	for {
		visible, closed, err := s.streamVisible(ctx, workspaceID, userID, id)
		if err != nil || !visible {
			return err
		}
		if ok, err := s.streamSend(ctx, out, id, st); err != nil || !ok {
			return err
		}
		if closed {
			out.send("end", "", struct{}{})
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ping.C:
			if !out.ping() {
				return nil
			}
		case <-tick.C:
		}
	}
}

func (s *Service) handleEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if _, err := loadTask(r.Context(), s.pool, cur, uid(r), id, false); err != nil {
		writeErr(w, err)
		return
	}
	var last int64
	if v, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); err == nil && v > 0 {
		last = v
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	// no-transform stops proxies (Next's gzip included) from buffering the stream.
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	out := sse{w: w, flush: rc.Flush, deadline: func() { _ = rc.SetWriteDeadline(time.Now().Add(streamWriteLimit)) }}
	if err := s.stream(r.Context(), out, cur.ID, uid(r), id, last); err != nil && r.Context().Err() == nil {
		slog.Error("tasks: event stream", "task", id, "error", err)
	}
}
