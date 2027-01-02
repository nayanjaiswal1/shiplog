package claude

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
)

const testKey = "sk-ant-test-secret-key"

func TestComplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != testKey || r.Header.Get("anthropic-version") != apiVersion {
			t.Errorf("request %s %v", r.URL.Path, r.Header)
		}
		var body struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
			System    string `json:"system"`
			Messages  []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "m1" || body.MaxTokens != 100 || body.System != "sys" ||
			len(body.Messages) != 1 || body.Messages[0].Role != "user" || body.Messages[0].Content != "hi" {
			t.Errorf("body %+v %v", body, err)
		}
		_, _ = w.Write([]byte(`{"model":"m1-2026","content":[{"type":"text","text":"a"},{"type":"thinking","thinking":"x"},{"type":"text","text":"b"}],
			"usage":{"input_tokens":10,"cache_creation_input_tokens":3,"cache_read_input_tokens":2,"output_tokens":7}}`))
	}))
	defer srv.Close()
	got, err := New(srv.URL).Complete(context.Background(), testKey, coding.CompleteRequest{Model: "m1", System: "sys", Prompt: "hi", MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	if got != (coding.CompleteResult{Text: "ab", Model: "m1-2026", InputTokens: 15, OutputTokens: 7}) {
		t.Fatalf("got %+v", got)
	}
}

func TestCompleteErrors(t *testing.T) {
	for _, tc := range []struct {
		status  int
		refused bool
	}{{401, true}, {403, true}, {529, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"x","message":"bad key ` + testKey + strings.Repeat("y", 400) + `"}}`))
		}))
		_, err := New(srv.URL).Complete(context.Background(), testKey, coding.CompleteRequest{Model: "m1", Prompt: "hi", MaxTokens: 1})
		srv.Close()
		if err == nil || errors.Is(err, coding.ErrKeyRefused) != tc.refused || strings.Contains(err.Error(), testKey) {
			t.Fatalf("%d: %v", tc.status, err)
		}
		if !tc.refused && (!strings.Contains(err.Error(), "529") || len(err.Error()) > 400) {
			t.Fatalf("%d: %v", tc.status, err)
		}
	}
}
