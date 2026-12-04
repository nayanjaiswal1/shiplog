package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAIProvider drives any OpenAI-compatible chat completions API with
// function tools: OpenAI, Gemini (generativelanguage.googleapis.com/v1beta/openai),
// Groq, DeepSeek, Mistral, OpenRouter, or a local Ollama/vLLM. Models without
// image input still work through read_page and find.
type OpenAIProvider struct {
	BaseURL string // e.g. https://api.openai.com/v1
	APIKey  string // empty for a local server
	Model   string
	HTTP    *http.Client
}

func (p *OpenAIProvider) Name() string { return "openai-compatible:" + p.Model }

func (p *OpenAIProvider) New() Conversation {
	c := &openaiConv{p: p}
	c.msgs = append(c.msgs, oaMsg{Role: "system", Content: systemPrompt})
	for _, t := range append(append([]toolSpec{}, browserTools...), shiplogTools...) {
		c.tools = append(c.tools, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.Schema,
		}})
	}
	return c
}

type oaCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaMsg struct {
	Role       string   `json:"role"`
	Content    any      `json:"content"` // string, []part or nil
	ToolCalls  []oaCall `json:"tool_calls,omitempty"`
	ToolCallID string   `json:"tool_call_id,omitempty"`
}

type openaiConv struct {
	p     *OpenAIProvider
	msgs  []oaMsg
	tools []map[string]any
}

func (c *openaiConv) AddUser(text string) {
	c.msgs = append(c.msgs, oaMsg{Role: "user", Content: text})
}

func (c *openaiConv) Next(ctx context.Context) (Reply, error) {
	c.trimImages()
	body, err := json.Marshal(map[string]any{"model": c.p.Model, "messages": c.msgs, "tools": c.tools, "parallel_tool_calls": true})
	if err != nil {
		return Reply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.p.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Reply{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.p.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.p.APIKey)
	}
	hc := c.p.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Minute}
	}
	res, err := hc.Do(req)
	if err != nil {
		return Reply{}, fmt.Errorf("model call failed: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return Reply{}, fmt.Errorf("read model reply: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return Reply{}, fmt.Errorf("model call failed: HTTP %d: %s", res.StatusCode, clean(string(raw), 300))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content   *string  `json:"content"`
				Refusal   *string  `json:"refusal"`
				ToolCalls []oaCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return Reply{}, fmt.Errorf("model reply is not a chat completion: %s", clean(string(raw), 300))
	}
	ch := out.Choices[0]
	r := Reply{Tokens: out.Usage.TotalTokens}
	switch {
	case ch.Message.Refusal != nil && *ch.Message.Refusal != "", ch.FinishReason == "content_filter":
		return r, ErrRefused
	case ch.FinishReason == "length":
		return r, ErrTooLong
	}
	m := oaMsg{Role: "assistant", ToolCalls: ch.Message.ToolCalls}
	if ch.Message.Content != nil {
		m.Content = *ch.Message.Content
		r.Text = strings.TrimSpace(*ch.Message.Content)
	}
	c.msgs = append(c.msgs, m)
	for i, tc := range ch.Message.ToolCalls {
		if tc.ID == "" { // some local servers omit ids
			tc.ID = fmt.Sprintf("call_%d_%d", len(c.msgs), i)
			c.msgs[len(c.msgs)-1].ToolCalls[i].ID = tc.ID
		}
		args := json.RawMessage(tc.Function.Arguments)
		if !json.Valid(args) {
			args = json.RawMessage("{}")
		}
		r.Calls = append(r.Calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Input: args, Browser: browserToolNames[tc.Function.Name]})
	}
	return r, nil
}

// AddResults appends tool messages. The chat API carries images only in user
// messages, so screenshots follow as one user message.
func (c *openaiConv) AddResults(outs []ToolOutput) {
	var images []any
	for _, o := range outs {
		text := o.Text
		if o.IsError {
			text = "Error: " + text
		}
		if o.URL != "" {
			text = strings.TrimSpace(text + "\n[page: " + o.URL + "]")
		}
		if text == "" {
			text = "Done"
		}
		c.msgs = append(c.msgs, oaMsg{Role: "tool", ToolCallID: o.Call.ID, Content: text})
		if o.Image != "" {
			images = append(images,
				map[string]any{"type": "text", "text": "Image from " + o.Call.Name + " (" + o.Call.ID + "):"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + o.Image}})
		}
	}
	if len(images) > 0 {
		c.msgs = append(c.msgs, oaMsg{Role: "user", Content: images})
	}
}

// trimImages keeps the last three image messages.
func (c *openaiConv) trimImages() {
	var idx []int
	for i, m := range c.msgs {
		if _, ok := m.Content.([]any); ok && m.Role == "user" {
			idx = append(idx, i)
		}
	}
	if len(idx) <= 6 {
		return
	}
	for _, i := range idx[:len(idx)-3] {
		c.msgs[i].Content = "[older screenshot removed]"
	}
}
