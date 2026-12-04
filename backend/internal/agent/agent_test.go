package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

type fakeBlock struct {
	text    string         // text block when set
	name    string         // tool_use name
	toolset string         // "browser" for toolset members
	input   map[string]any // tool input
}

// fakeClaude streams one scripted turn per request and records request bodies.
type fakeClaude struct {
	mu    sync.Mutex
	turns [][]fakeBlock
	reqs  []string
}

func (f *fakeClaude) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	n := len(f.reqs)
	f.reqs = append(f.reqs, string(body))
	var turn []fakeBlock
	if n < len(f.turns) {
		turn = f.turns[n]
	} else {
		turn = []fakeBlock{{text: "Done."}}
	}
	f.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	send := func(ev string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, b)
	}
	send("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": fmt.Sprintf("msg_%d", n), "type": "message", "role": "assistant", "model": "claude-opus-5-5",
		"content": []any{}, "stop_reason": nil, "usage": map[string]any{"input_tokens": 100, "output_tokens": 1},
	}})
	stop := "end_turn"
	for i, b := range turn {
		if b.text != "" {
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "text", "text": ""}})
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "text_delta", "text": b.text}})
		} else {
			stop = "tool_use"
			cb := map[string]any{"type": "tool_use", "id": fmt.Sprintf("tu_%d_%d", n, i), "name": b.name, "input": map[string]any{}}
			if b.toolset != "" {
				cb["toolset_name"] = b.toolset
			}
			in, _ := json.Marshal(b.input)
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": cb})
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(in)}})
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
	}
	send("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 20}})
	send("message_stop", map[string]any{"type": "message_stop"})
}

func (f *fakeClaude) req(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.reqs) {
		return ""
	}
	return f.reqs[i]
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestAgentLoop(t *testing.T) {
	tab, eg, base := newTestTab(t)
	fake := &fakeClaude{turns: [][]fakeBlock{
		{ // a batch whose second action fails: the third must not run
			{name: "navigate", toolset: "browser", input: map[string]any{"url": base + "/"}},
			{name: "left_click", toolset: "browser", input: map[string]any{"target": map[string]any{"type": "coordinate", "x": 5000, "y": 5000}}},
			{name: "key", toolset: "browser", input: map[string]any{"text": "Enter"}},
		},
		{{name: "request_human_takeover", input: map[string]any{"reason": "Sign in with your account."}}},
		{{name: "add_assertion", input: map[string]any{"kind": "text", "text": "Find something"}}},
		{{text: "The page works."}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	m := Model{
		Provider: &AnthropicProvider{
			Client: anthropic.NewClient(option.WithAPIKey("test"), option.WithBaseURL(srv.URL), option.WithMaxRetries(0)),
			Model:  "claude-opus-5-5", Effort: anthropic.OutputConfigEffortMedium,
		},
		Limits: Limits{MaxTurns: 10, RunTime: 2 * time.Minute, MaxTokens: 1_000_000},
	}
	s := newSession("s1", "u1", m, tab, eg, 0)
	drive(t, s, base)
	first := fake.req(1)
	for _, want := range []string{`"toolset_name":"browser"`, `"is_error":true`, "outside the 1280x800 viewport", "Not executed: an earlier action in this turn failed.", `"type":"browser_state"`} {
		if !strings.Contains(first, want) {
			t.Errorf("second request lacks %s", want)
		}
	}
	if !strings.Contains(fake.req(2), "handed control back") {
		t.Error("takeover result missing")
	}
	if !strings.Contains(fake.req(3), "Assertion holds") {
		t.Error("assertion result missing")
	}
	if !strings.Contains(fake.req(0), `"browser_toolset_20260801"`) || !strings.Contains(fake.req(0), `"javascript_exec":{"enabled":false}`) {
		t.Errorf("toolset config not sent as expected:\n%.2000s", fake.req(0))
	}
}

// fakeOpenAI serves scripted chat completions in the OpenAI format.
type fakeOpenAI struct {
	mu    sync.Mutex
	turns [][]fakeBlock
	reqs  []string
}

func (f *fakeOpenAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	n := len(f.reqs)
	f.reqs = append(f.reqs, string(body))
	turn := []fakeBlock{{text: "Done."}}
	if n < len(f.turns) {
		turn = f.turns[n]
	}
	f.mu.Unlock()
	if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	msg := map[string]any{"role": "assistant", "content": nil}
	finish := "stop"
	var calls []any
	for i, b := range turn {
		if b.text != "" {
			msg["content"] = b.text
			continue
		}
		args, _ := json.Marshal(b.input)
		calls = append(calls, map[string]any{"id": fmt.Sprintf("call_%d_%d", n, i), "type": "function",
			"function": map[string]any{"name": b.name, "arguments": string(args)}})
		finish = "tool_calls"
	}
	if calls != nil {
		msg["tool_calls"] = calls
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   map[string]any{"total_tokens": 120},
	})
}

func (f *fakeOpenAI) req(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.reqs) {
		return ""
	}
	return f.reqs[i]
}

// The same agent runs on any OpenAI-compatible model (OpenAI, Gemini, Groq,
// Ollama...): browser actions are plain function tools there.
func TestAgentLoopOpenAICompatible(t *testing.T) {
	tab, eg, base := newTestTab(t)
	fake := &fakeOpenAI{turns: [][]fakeBlock{
		{
			{name: "navigate", input: map[string]any{"url": base + "/"}},
			{name: "left_click", input: map[string]any{"target": map[string]any{"type": "coordinate", "x": 5000, "y": 5000}}},
			{name: "key", input: map[string]any{"text": "Enter"}},
		},
		{{name: "request_human_takeover", input: map[string]any{"reason": "Sign in with your account."}}},
		{{name: "add_assertion", input: map[string]any{"kind": "text", "text": "Find something"}}},
		{{text: "The page works."}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	m := Model{
		Provider: &OpenAIProvider{BaseURL: srv.URL + "/v1", APIKey: "test", Model: "any-model"},
		Limits:   Limits{MaxTurns: 10, RunTime: 2 * time.Minute, MaxTokens: 1_000_000},
	}
	s := newSession("s2", "u1", m, tab, eg, 0)
	drive(t, s, base)

	first := fake.req(0)
	for _, want := range []string{`"name":"navigate"`, `"name":"read_page"`, `"name":"request_human_takeover"`, `"model":"any-model"`} {
		if !strings.Contains(first, want) {
			t.Errorf("first request lacks %s", want)
		}
	}
	if strings.Contains(first, "javascript") {
		t.Error("script execution must not be offered")
	}
	second := fake.req(1)
	for _, want := range []string{`"role":"tool"`, `"tool_call_id":"call_0_1"`, "outside the 1280x800 viewport", "Not executed: an earlier action in this turn failed."} {
		if !strings.Contains(second, want) {
			t.Errorf("second request lacks %s", want)
		}
	}
	if !strings.Contains(fake.req(3), "Assertion holds") {
		t.Error("assertion result missing")
	}
}

// drive runs the shared scenario: a failing batch, a human takeover, an
// assertion, then a final answer. The fake model scripts it per provider.
func drive(t *testing.T, s *Session, base string) {
	t.Helper()
	_, events, unsubscribe := s.Subscribe()
	defer unsubscribe()
	go func() {
		for range events { // drain frames
		}
	}()

	if err := s.Send("Check the home page"); err != nil {
		t.Fatal(err)
	}
	if err := s.Send("again"); err != ErrBusy {
		t.Errorf("second Send while working: %v, want ErrBusy", err)
	}
	waitFor(t, "takeover", func() bool { return s.State() == "takeover" })
	if !s.UserControls() {
		t.Error("user should control the browser during takeover")
	}
	if err := s.Resume(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "idle", func() bool { return s.State() == "idle" })

	_, start, steps := s.Recording()
	if start != base+"/" || len(steps) < 2 || steps[len(steps)-1].Action != "expect_text" {
		t.Errorf("recording: start %q steps %+v", start, steps)
	}
	past, _, unsub2 := s.Subscribe()
	unsub2()
	var chat []string
	gotFrame := false
	for _, e := range past {
		gotFrame = gotFrame || e.Kind == "frame" && e.Data != ""
		if e.Kind == "message" {
			chat = append(chat, e.Role+": "+e.Text)
		}
	}
	if !gotFrame {
		t.Error("a viewer who joins late gets no frame of the page")
	}
	joined := strings.Join(chat, "\n")
	for _, want := range []string{"user: Check the home page", "Please take over for this step", "assistant: The page works."} {
		if !strings.Contains(joined, want) {
			t.Errorf("chat lacks %q:\n%s", want, joined)
		}
	}
}
