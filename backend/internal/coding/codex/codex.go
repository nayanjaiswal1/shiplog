// Package codex runs OpenAI's Codex CLI (`codex exec --json`) as a coding
// agent. The CLI version is pinned in deploy/agent/Dockerfile; testdata holds
// its output for the parser tests.
package codex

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
const Name = "codex"

// DefaultBaseURL is OpenAI's API; the gateway calls nothing else.
const DefaultBaseURL = "https://api.openai.com"

// Agent is Codex.
type Agent struct {
	baseURL string
	client  *http.Client
}

var _ coding.Agent = (*Agent)(nil)

// New returns the Codex agent. baseURL "" is DefaultBaseURL (tests pass a
// local server).
func New(baseURL string) *Agent {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Agent{baseURL: strings.TrimRight(baseURL, "/"), client: &http.Client{Timeout: 15 * time.Second}}
}

// Name implements coding.Agent.
func (a *Agent) Name() string { return Name }

// Upstream implements coding.Agent. Codex reads OPENAI_BASE_URL with the
// API version in it, and CODEX_API_KEY in `codex exec`.
func (a *Agent) Upstream() coding.Upstream {
	return coding.Upstream{
		BaseURL:   a.baseURL,
		KeyHeader: "Authorization",
		KeyPrefix: "Bearer ",
		Paths:     []string{"/v1/responses"},
		// What the CLI sends besides the key: the beta flag of the Responses
		// stream, its client name and the session used for prompt caching.
		// Never Authorization, Cookie or Chatgpt-Account-Id.
		Headers:     []string{"Openai-Beta", "Originator", "Session_id"},
		BaseURLEnv:  "OPENAI_BASE_URL",
		BaseURLPath: "/v1",
		KeyEnv:      "CODEX_API_KEY",
	}
}

// Check lists models with the key: 401 or 403 means refused.
func (a *Agent) Check(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/v1/models", nil)
	if err != nil {
		return fmt.Errorf("codex: check key: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("codex: check key: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return coding.ErrKeyRefused
	default:
		return fmt.Errorf("codex: check key: openai answered %d", resp.StatusCode)
	}
}

// Command implements coding.Agent. The prompt goes in on stdin ("-"), so it
// never shows in a process list. Approvals and Codex's own sandbox are off:
// the container is the boundary (design §10.1); this must never run on a host.
// ponytail: Env is empty: `codex exec` makes no update check (that is the
// interactive CLI) and sends telemetry only when $HOME/.codex/config.toml
// turns it on, which shiplog never writes. Recheck when the pin changes.
func (a *Agent) Command(t coding.Turn) (coding.Exec, error) {
	if err := coding.CheckTurn(t); err != nil {
		return coding.Exec{}, err
	}
	args := []string{"codex", "exec", "--json", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox"}
	if t.Model != "" {
		args = append(args, "-m", t.Model)
	}
	stdin := t.Prompt
	if t.Session != "" {
		args = append(args, "resume", t.Session)
	} else if t.Note != "" {
		// Codex has no system prompt flag: the rules open the first message.
		stdin = "<shiplog-instructions>\n" + t.Note + "\n</shiplog-instructions>\n\n" + t.Prompt
	}
	return coding.Exec{Args: append(args, "-"), Env: map[string]string{}, Stdin: stdin}, nil
}

// Lines of `codex exec --json`. Only the fields used are declared.
type line struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Item     *item  `json:"item"`
	Usage    *struct {
		InputTokens       int64 `json:"input_tokens"`
		CachedInputTokens int64 `json:"cached_input_tokens"`
		OutputTokens      int64 `json:"output_tokens"`
	} `json:"usage"`
	Error   *struct{ Message string } `json:"error"`
	Message string                    `json:"message"`
}

type item struct {
	ID               string                    `json:"id"`
	Type             string                    `json:"type"`
	Text             string                    `json:"text"`
	Command          string                    `json:"command"`
	AggregatedOutput string                    `json:"aggregated_output"`
	ExitCode         *int                      `json:"exit_code"`
	Status           string                    `json:"status"`
	Changes          []change                  `json:"changes"`
	Server           string                    `json:"server"`
	Tool             string                    `json:"tool"`
	Arguments        json.RawMessage           `json:"arguments"`
	Result           json.RawMessage           `json:"result"`
	Error            *struct{ Message string } `json:"error"`
	Query            string                    `json:"query"`
}

type change struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// Parse implements coding.Agent. Fields are not cut: the caller redacts
// secrets first, then clips, so no part of a secret survives a cut.
func (a *Agent) Parse(raw []byte) []coding.Event {
	var l line
	if err := json.Unmarshal(raw, &l); err != nil {
		return rawEvent(raw)
	}
	switch l.Type {
	case "thread.started":
		if l.ThreadID != "" {
			return []coding.Event{{Kind: coding.KindStarted, Session: l.ThreadID}}
		}
	case "item.started":
		if l.Item != nil {
			if e, ok := toolStarted(l.Item); ok && (l.Item.Type == "command_execution" || l.Item.Type == "mcp_tool_call") {
				return []coding.Event{e}
			}
		}
	case "item.completed":
		if l.Item != nil {
			if out := completed(l.Item); out != nil {
				return out
			}
		}
	case "turn.completed":
		e := coding.Event{Kind: coding.KindTurnFinished, Usage: &coding.Usage{}}
		if l.Usage != nil {
			e.Usage = &coding.Usage{InputTokens: l.Usage.InputTokens, CacheReadTokens: l.Usage.CachedInputTokens, OutputTokens: l.Usage.OutputTokens}
		}
		return []coding.Event{e}
	case "turn.failed":
		e := coding.Event{Kind: coding.KindTurnFinished, Failed: true, Text: "turn failed"}
		if l.Error != nil && l.Error.Message != "" {
			e.Text = l.Error.Message
		}
		return []coding.Event{e}
	case "error":
		return []coding.Event{{Kind: coding.KindError, Text: l.Message}}
	}
	return rawEvent(raw)
}

func rawEvent(raw []byte) []coding.Event {
	return []coding.Event{{Kind: coding.KindRaw, Text: string(raw)}}
}

// completed turns a finished item into events; nil for a type it does not
// know. ponytail: file_change and web_search come as item.completed only
// (no item.started in 0.147.0), so both their tool events come from it; a
// later CLI that also starts them shows that line as raw until it is mapped.
func completed(it *item) []coding.Event {
	switch it.Type {
	case "agent_message":
		return []coding.Event{{Kind: coding.KindMessage, Text: it.Text}}
	case "reasoning":
		return []coding.Event{{Kind: coding.KindThinking, Text: it.Text}}
	case "command_execution":
		failed := it.Status == "failed" || (it.ExitCode != nil && *it.ExitCode != 0)
		return []coding.Event{{Kind: coding.KindToolFinished, ToolID: it.ID, Output: it.AggregatedOutput, Failed: failed}}
	case "mcp_tool_call":
		e := coding.Event{Kind: coding.KindToolFinished, ToolID: it.ID, Failed: it.Status == "failed" || it.Error != nil}
		if it.Error != nil {
			e.Output = it.Error.Message
		} else if len(it.Result) > 0 && string(it.Result) != "null" {
			e.Output = string(it.Result)
		}
		return []coding.Event{e}
	case "web_search":
		start, _ := toolStarted(it)
		return []coding.Event{start, {Kind: coding.KindToolFinished, ToolID: it.ID, Failed: it.Status == "failed"}}
	case "file_change":
		start, _ := toolStarted(it)
		failed := it.Status == "failed"
		lines := make([]string, 0, len(it.Changes))
		for _, c := range it.Changes {
			lines = append(lines, c.Kind+" "+relPath(c.Path))
		}
		out := []coding.Event{start, {Kind: coding.KindToolFinished, ToolID: it.ID, Output: strings.Join(lines, "\n"), Failed: failed}}
		if !failed {
			for _, c := range it.Changes {
				out = append(out, coding.Event{Kind: coding.KindFileChanged, Tool: "apply_patch", Path: relPath(c.Path)})
			}
		}
		return out
	}
	return nil
}

// toolStarted is the tool_started event of a tool item.
func toolStarted(it *item) (coding.Event, bool) {
	e := coding.Event{Kind: coding.KindToolStarted, ToolID: it.ID}
	var in any
	switch it.Type {
	case "command_execution":
		e.Tool, in = "shell", map[string]string{"command": it.Command}
	case "file_change":
		e.Tool, in = "apply_patch", map[string][]change{"changes": it.Changes}
	case "web_search":
		e.Tool, in = "web_search", map[string]string{"query": it.Query}
	case "mcp_tool_call":
		e.Tool = it.Server + "/" + it.Tool
		if len(it.Arguments) > 0 {
			e.Input = string(it.Arguments)
		}
		return e, true
	default:
		return e, false
	}
	j, err := json.Marshal(in)
	if err != nil {
		return e, false
	}
	e.Input = string(j)
	return e, true
}

// relPath shows paths inside the workspace relative to it.
func relPath(p string) string {
	if rest, ok := strings.CutPrefix(p, "/code/"); ok {
		return rest
	}
	return p
}
