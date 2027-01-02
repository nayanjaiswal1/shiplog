// Package coding is the coding agent: one CLI process per message inside the
// task's agent container, its output turned into common events. Each CLI is
// one package (claude/, later codex/) implementing Agent and passing the
// shared contract test in codingtest. Not to be confused with internal/agent,
// the browser agent.
package coding

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Agent is one coding agent CLI.
type Agent interface {
	// Name is the provider name stored on tasks and keys, e.g. "claude".
	Name() string
	// Upstream is the model API the runner's gateway forwards to.
	Upstream() Upstream
	// Check asks the provider whether key is a usable API key. It returns
	// ErrKeyRefused when the provider refuses it and another error when the
	// provider could not be asked.
	Check(ctx context.Context, key string) error
	// Command is what to run in the agent container for one message.
	Command(t Turn) (Exec, error)
	// Parse turns one line of the CLI's output into common events. A line it
	// does not know becomes one KindRaw event; it never fails. Fields are
	// not cut or redacted: the caller redacts, then calls Clip.
	Parse(line []byte) []Event
}

// ErrKeyRefused means the provider said the key is not valid.
var ErrKeyRefused = errors.New("coding: the provider refused the key")

// Upstream describes the provider's API for the gateway and the container.
type Upstream struct {
	BaseURL   string // e.g. "https://api.anthropic.com"; nothing else is ever called
	KeyHeader string // request header that carries the key, e.g. "x-api-key"
	// KeyPrefix comes before the key (and the pass) in KeyHeader, e.g.
	// "Bearer " for "Authorization: Bearer <key>"; "" = the bare key.
	KeyPrefix string
	Paths     []string // the only POST paths the gateway forwards
	// Headers are the request headers the gateway forwards besides
	// Content-Type and Accept, canonical form; every other one is dropped.
	Headers []string
	// BaseURLEnv and KeyEnv are the CLI's settings for another API address
	// and the key: the container gets the gateway address and the turn's
	// pass in them, never the real key.
	BaseURLEnv, KeyEnv string
	// BaseURLPath is appended to the gateway address in BaseURLEnv, for a
	// CLI whose base URL includes the API version (Codex: "/v1"); "" none.
	BaseURLPath string
}

// Turn is one message to the agent.
type Turn struct {
	Prompt  string // 1..MaxPrompt bytes
	Session string // "" starts a new session; else continue it
	Model   string // "" = the CLI's default
	// Note is shiplog's system note, appended to the CLI's system prompt.
	Note string
}

// Exec is the process for one turn. The runner runs Args in /code with Env
// added and the turn's pass in Upstream.KeyEnv, and writes Stdin to it.
type Exec struct {
	Args  []string
	Env   map[string]string // never secret
	Stdin string
}

// Event kinds. The list is closed: the API refuses any other.
const (
	KindStarted      = "started"       // Session, Model
	KindMessage      = "message"       // Text
	KindThinking     = "thinking"      // Text
	KindToolStarted  = "tool_started"  // Tool, ToolID, Input
	KindToolFinished = "tool_finished" // ToolID, Output, Failed
	KindFileChanged  = "file_changed"  // Path, Tool
	KindTurnFinished = "turn_finished" // Text (summary), Failed, Session, Usage
	KindError        = "error"         // Text
	KindRaw          = "raw"           // Text: a line no rule knows, shown folded
)

// Kinds lists every event kind.
var Kinds = []string{KindStarted, KindMessage, KindThinking, KindToolStarted, KindToolFinished,
	KindFileChanged, KindTurnFinished, KindError, KindRaw}

// Event is one common event. Its JSON is what the runner reports, the API
// stores and the dashboard shows.
type Event struct {
	Kind    string `json:"kind"`
	Text    string `json:"text,omitempty"`
	Tool    string `json:"tool,omitempty"`
	ToolID  string `json:"tool_id,omitempty"`
	Input   string `json:"input,omitempty"`  // tool input as JSON text
	Output  string `json:"output,omitempty"` // tool output
	Failed  bool   `json:"failed,omitempty"`
	Path    string `json:"path,omitempty"` // relative to /code when inside it
	Session string `json:"session,omitempty"`
	Model   string `json:"model,omitempty"`
	Usage   *Usage `json:"usage,omitempty"`
}

// Usage of a turn as the CLI reports it. The gateway's own count is what
// limits and Usage use; this is shown in the chat.
type Usage struct {
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

// Bounds.
const (
	MaxPrompt = 32 << 10 // bytes of one message
	MaxField  = 16 << 10 // bytes of one event text field; the rest is cut
)

// cutMark ends a field that was cut.
const cutMark = "\n[cut]"

// Clip cuts every text field of e to MaxField bytes on a character boundary.
func (e Event) Clip() Event {
	for _, f := range []*string{&e.Text, &e.Input, &e.Output} {
		*f = Cut(*f, MaxField)
	}
	e.Tool, e.ToolID, e.Path = Cut(e.Tool, 200), Cut(e.ToolID, 200), Cut(e.Path, 1000)
	e.Session, e.Model = Cut(e.Session, 100), Cut(e.Model, 100)
	return e
}

// Cut returns s cut to at most n bytes on a character boundary, ending in
// a mark when anything was removed. Invalid UTF-8 is replaced and NUL
// removed, as Postgres refuses it in text and jsonb.
func Cut(s string, n int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
	if len(s) <= n {
		return s
	}
	end := max(n-len(cutMark), 0)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + cutMark
}

var (
	modelRe   = regexp.MustCompile(`^[A-Za-z0-9._\[\]-]{1,100}$`)
	sessionRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
)

// ValidModel reports whether m is an acceptable model name (as the CLI and
// the tables take it); "" is not.
func ValidModel(m string) bool { return modelRe.MatchString(m) }

// ValidSession reports whether s is an acceptable session id; "" is not.
func ValidSession(s string) bool { return sessionRe.MatchString(s) }

// CheckTurn validates a turn at the boundary; every Agent's Command calls it.
func CheckTurn(t Turn) error {
	switch {
	case t.Prompt == "" || len(t.Prompt) > MaxPrompt || !utf8.ValidString(t.Prompt):
		return errors.New("coding: prompt must be 1..32768 bytes of UTF-8")
	case t.Session != "" && !ValidSession(t.Session):
		return errors.New("coding: bad session id")
	case t.Model != "" && !ValidModel(t.Model):
		return errors.New("coding: bad model name")
	case len(t.Note) > MaxField || !utf8.ValidString(t.Note):
		return errors.New("coding: note too long")
	}
	return nil
}
