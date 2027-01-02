// Package claude runs Claude Code (`claude -p --output-format stream-json`)
// as a coding agent. The CLI version is pinned in deploy/agent/Dockerfile;
// testdata holds its output for the parser tests.
package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
)

// Name of the provider on tasks and keys.
const Name = "claude"

// DefaultBaseURL is Anthropic's API; the gateway calls nothing else.
const DefaultBaseURL = "https://api.anthropic.com"

// apiVersion is the anthropic-version header Check sends.
const apiVersion = "2023-06-01"

// Agent is Claude Code.
type Agent struct {
	baseURL string
	client  *http.Client
}

var _ coding.Agent = (*Agent)(nil)

// New returns the Claude agent. baseURL "" is DefaultBaseURL (tests pass a
// local server).
func New(baseURL string) *Agent {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Agent{baseURL: strings.TrimRight(baseURL, "/"), client: &http.Client{Timeout: 15 * time.Second}}
}

// Name implements coding.Agent.
func (a *Agent) Name() string { return Name }

// Upstream implements coding.Agent.
func (a *Agent) Upstream() coding.Upstream {
	return coding.Upstream{
		BaseURL:    a.baseURL,
		KeyHeader:  "x-api-key",
		Paths:      []string{"/v1/messages", "/v1/messages/count_tokens"},
		Headers:    []string{"Anthropic-Version", "Anthropic-Beta"},
		BaseURLEnv: "ANTHROPIC_BASE_URL",
		KeyEnv:     "ANTHROPIC_API_KEY",
	}
}

// Check lists models with the key: 401 or 403 means refused.
func (a *Agent) Check(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/v1/models?limit=1", nil)
	if err != nil {
		return fmt.Errorf("claude: check key: %w", err)
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", apiVersion)
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("claude: check key: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return coding.ErrKeyRefused
	default:
		return fmt.Errorf("claude: check key: anthropic answered %d", resp.StatusCode)
	}
}

// env turns off everything the CLI would send anywhere but the gateway.
var env = map[string]string{
	"DISABLE_AUTOUPDATER":                      "1",
	"DISABLE_TELEMETRY":                        "1",
	"DISABLE_ERROR_REPORTING":                  "1",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
}

// Command implements coding.Agent. The prompt goes in on stdin, so it never
// shows in a process list. Permission prompts are off: the container is the
// boundary (design §10.1); this must never run on a host.
func (a *Agent) Command(t coding.Turn) (coding.Exec, error) {
	if err := coding.CheckTurn(t); err != nil {
		return coding.Exec{}, err
	}
	args := []string{"claude", "-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "bypassPermissions"}
	if t.Model != "" {
		args = append(args, "--model", t.Model)
	}
	if t.Session != "" {
		args = append(args, "--resume", t.Session)
	}
	if t.Note != "" {
		args = append(args, "--append-system-prompt", t.Note)
	}
	e := make(map[string]string, len(env))
	for k, v := range env {
		e[k] = v
	}
	return coding.Exec{Args: args, Env: e, Stdin: t.Prompt}, nil
}

// Lines of stream-json. Only the fields used are declared.
type line struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	SessionID string          `json:"session_id"`
	Model     string          `json:"model"`
	Message   *message        `json:"message"`
	IsError   bool            `json:"is_error"`
	Result    string          `json:"result"`
	CostUSD   float64         `json:"total_cost_usd"`
	Usage     *usage          `json:"usage"`
	Errors    json.RawMessage `json:"errors"`
}

type message struct {
	Content json.RawMessage `json:"content"` // string or blocks
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"` // tool_result: string or blocks
	IsError   bool            `json:"is_error"`
}

type usage struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_input_tokens"`
	CacheWriteTokens int64 `json:"cache_creation_input_tokens"`
}

// editTools write the file named in their input's file_path or notebook_path.
var editTools = map[string]bool{"Edit": true, "MultiEdit": true, "Write": true, "NotebookEdit": true}

// Parse implements coding.Agent. Fields are not cut: the caller redacts
// secrets first, then clips, so no part of a secret survives a cut.
func (a *Agent) Parse(raw []byte) []coding.Event {
	var l line
	if err := json.Unmarshal(raw, &l); err != nil || l.Type == "" {
		return []coding.Event{{Kind: coding.KindRaw, Text: string(raw)}}
	}
	switch {
	case l.Type == "system" && l.Subtype == "init":
		return []coding.Event{{Kind: coding.KindStarted, Session: l.SessionID, Model: l.Model}}
	case l.Type == "assistant" && l.Message != nil:
		return assistant(raw, l.Message.Content)
	case l.Type == "user" && l.Message != nil:
		return toolResults(l.Message.Content)
	case l.Type == "result":
		e := coding.Event{Kind: coding.KindTurnFinished, Text: l.Result, Failed: l.IsError, Session: l.SessionID}
		if l.IsError && e.Text == "" {
			e.Text = strings.TrimSpace(l.Subtype + " " + string(l.Errors))
		}
		if l.Usage != nil {
			e.Usage = &coding.Usage{InputTokens: l.Usage.InputTokens, OutputTokens: l.Usage.OutputTokens,
				CacheReadTokens: l.Usage.CacheReadTokens, CacheWriteTokens: l.Usage.CacheWriteTokens, CostUSD: l.CostUSD}
		}
		return []coding.Event{e}
	}
	return []coding.Event{{Kind: coding.KindRaw, Text: string(raw)}}
}

func assistant(raw []byte, content json.RawMessage) []coding.Event {
	var blocks []block
	if err := json.Unmarshal(content, &blocks); err != nil {
		return []coding.Event{{Kind: coding.KindRaw, Text: string(raw)}}
	}
	var out []coding.Event
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if b.Text != "" {
				out = append(out, coding.Event{Kind: coding.KindMessage, Text: b.Text})
			}
		case "thinking":
			if b.Thinking != "" {
				out = append(out, coding.Event{Kind: coding.KindThinking, Text: b.Thinking})
			}
		case "redacted_thinking":
			// Encrypted by the provider; nothing to show.
		case "tool_use":
			out = append(out, coding.Event{Kind: coding.KindToolStarted, Tool: b.Name, ToolID: b.ID, Input: string(b.Input)})
			if editTools[b.Name] {
				var in struct {
					FilePath     string `json:"file_path"`
					NotebookPath string `json:"notebook_path"`
				}
				if json.Unmarshal(b.Input, &in) == nil && in.FilePath+in.NotebookPath != "" {
					out = append(out, coding.Event{Kind: coding.KindFileChanged, Tool: b.Name, Path: relPath(in.FilePath + in.NotebookPath)})
				}
			}
		default:
			if j, err := json.Marshal(b); err == nil {
				out = append(out, coding.Event{Kind: coding.KindRaw, Text: string(j)})
			}
		}
	}
	return out
}

func toolResults(content json.RawMessage) []coding.Event {
	var blocks []block
	if json.Unmarshal(content, &blocks) != nil {
		return nil // a plain user text: the prompt or a CLI reminder, not shown
	}
	var out []coding.Event
	for _, b := range blocks {
		if b.Type == "tool_result" {
			out = append(out, coding.Event{Kind: coding.KindToolFinished, ToolID: b.ToolUseID, Output: resultText(b.Content), Failed: b.IsError})
		}
	}
	return out
}

// resultText is a tool result's content: a string, or the text of its blocks.
func resultText(c json.RawMessage) string {
	var s string
	if json.Unmarshal(c, &s) == nil {
		return s
	}
	var blocks []block
	if json.Unmarshal(c, &blocks) != nil {
		return string(c)
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		} else {
			parts = append(parts, "["+b.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

// relPath shows paths inside the workspace relative to it.
func relPath(p string) string {
	if rest, ok := strings.CutPrefix(p, "/code/"); ok {
		return rest
	}
	return p
}
