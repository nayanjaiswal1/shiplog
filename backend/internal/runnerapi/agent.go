package runnerapi

import (
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
)

// Paths of the coding agent (milestone 2).
const (
	// PathAgentKey: POST AgentKeyRequest → AgentKeyResponse. The real key,
	// kept only in the runner's memory.
	PathAgentKey = "/api/runner/tasks/{id}/agent-key"
	// PathMessage: POST MessageReport → 204. {message} is the decimal id.
	PathMessage = "/api/runner/tasks/{id}/messages/{message}"
	// PathUsage: POST UsageReport → 204.
	PathUsage = "/api/runner/tasks/{id}/usage"
)

// Message states. The API sets queued and stopped; the runner sets running,
// done and failed.
const (
	MessageQueued  = "queued"
	MessageRunning = "running"
	MessageDone    = "done"
	MessageFailed  = "failed"
	MessageStopped = "stopped"
)

// Reasons a message failed, so the dashboard can say what the user must do.
const (
	ReasonAgent = ""      // the CLI failed or exited with an error
	ReasonLimit = "limit" // a limit of the key was reached
	ReasonKey   = "key"   // the key was paused, removed or refused by the provider
)

// Bounds of the agent protocol.
const (
	MaxQueuedMessages  = 20       // queued per task; the API answers 409 above
	MaxAgentEvents     = 200      // events in one MessageReport
	MaxAgentEventBytes = 64 << 10 // JSON of one event
	MaxUsageItems      = 100      // items in one UsageReport
)

// AgentTask is the agent part of a poll's Task. The runner runs one turn at
// a time per task: the oldest message, when Key is set. A message that
// leaves Messages (stopped, or the task deleted) is ended at once: its
// process is killed and its pass revoked.
type AgentTask struct {
	Provider string `json:"provider"` // coding.Agent Name, e.g. "claude"
	Model    string `json:"model"`    // task default; "" = the CLI's
	// Session is the last session id reported; "" before the first turn.
	Session string `json:"session"`
	// Key is the key the task's turns use; nil when it has none it may use
	// (none chosen, paused, deleted, not allowed for the project). With nil
	// the runner revokes the task's passes and starts no turn.
	Key *AgentKeyRef `json:"key"`
	// Messages are the queued and running ones, oldest first, at most
	// MaxQueuedMessages+1.
	Messages []AgentMessage `json:"messages"`
}

// AgentKeyRef names the key without its value.
type AgentKeyRef struct {
	ID string `json:"id"`
	// Version changes when the key is replaced or its limits or projects
	// change; the runner then fetches it again before the next request.
	Version int64 `json:"version"`
}

// AgentMessage is one message to run as a turn.
type AgentMessage struct {
	ID     int64  `json:"id"`
	Body   string `json:"body"`
	Model  string `json:"model"`  // "" = AgentTask.Model
	Status string `json:"status"` // queued | running
	// Events is the index a re-run of a running message starts its events
	// at: one more than the highest stored (0 when none), so a run after a
	// runner restart does not collide with the first run's events.
	Events int `json:"events"`
	// Handover (milestone 6) is set on the first message after the task
	// switched agent: what happened so far, at most MaxHandover bytes. The
	// runner appends it to the turn's system note when the turn starts a
	// new session.
	Handover string `json:"handover"`
}

// MaxHandover bounds AgentMessage.Handover.
const MaxHandover = 8 << 10

// AgentKeyRequest asks for the task's key. The API answers 409 unless
// KeyID is the task's current key, it is not paused and the task is
// desired running and not closed.
type AgentKeyRequest struct {
	KeyID string `json:"key_id"`
}

// AgentKeyResponse is the key and its limits. Value never leaves the
// runner's memory: not to disk, logs, events or any container.
type AgentKeyResponse struct {
	KeyID    string      `json:"key_id"`
	Version  int64       `json:"version"`
	Provider string      `json:"provider"`
	Value    string      `json:"value"`
	Limits   AgentLimits `json:"limits"`
	// Tokens (input plus output) already counted: by this task on this key,
	// and by every task on this key today (UTC).
	UsedByTask int64 `json:"used_by_task"`
	UsedToday  int64 `json:"used_today"`
}

// AgentLimits of a key; 0 or empty means none.
type AgentLimits struct {
	TaskTokens        int64    `json:"task_tokens"`
	DayTokens         int64    `json:"day_tokens"`
	RequestsPerMinute int      `json:"requests_per_minute"`
	Models            []string `json:"models"` // never null
}

// MessageReport moves a message on and carries its events. Status "" sends
// only events. Reports for a stopped message still store events and the
// session; their status is ignored.
type MessageReport struct {
	Status  string       `json:"status"`  // "" | running | done | failed
	Reason  string       `json:"reason"`  // with failed: ReasonAgent, ReasonLimit or ReasonKey
	Detail  string       `json:"detail"`  // with failed: at most 2000 characters
	Session string       `json:"session"` // "" or coding.ValidSession; stored on the task
	Events  []AgentEvent `json:"events"`  // at most MaxAgentEvents
}

// AgentEvent is one common event of a turn. Index counts from 0 within the
// message; an index already stored is ignored, so a retried report is safe.
type AgentEvent struct {
	Index int       `json:"index"`
	At    time.Time `json:"at"`
	coding.Event
}

// UsageReport adds what the gateway counted since the last report.
type UsageReport struct {
	Items []UsageItem `json:"items"` // 1..MaxUsageItems
}

// UsageItem is counted for one key, message (its person) and model.
type UsageItem struct {
	KeyID        string `json:"key_id"`
	MessageID    int64  `json:"message_id"`
	Model        string `json:"model"`
	Requests     int64  `json:"requests"`
	InputTokens  int64  `json:"input_tokens"` // input, cache reads and cache writes
	OutputTokens int64  `json:"output_tokens"`
}

// ValidMessageReport checks a report's fields that need no database.
func ValidMessageReport(r MessageReport) bool {
	switch r.Status {
	case "", MessageRunning, MessageDone, MessageFailed:
	default:
		return false
	}
	if r.Reason != ReasonAgent && (r.Status != MessageFailed || (r.Reason != ReasonLimit && r.Reason != ReasonKey)) {
		return false
	}
	return (r.Session == "" || coding.ValidSession(r.Session)) && len(r.Events) <= MaxAgentEvents
}
