package codex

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

const testKey = "sk-proj-test-secret-key"

func TestComplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("request %s %v", r.URL.Path, r.Header)
		}
		var body struct {
			Model           string `json:"model"`
			Instructions    string `json:"instructions"`
			Input           string `json:"input"`
			MaxOutputTokens int    `json:"max_output_tokens"`
			Store           *bool  `json:"store"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "gpt-x" || body.Instructions != "sys" ||
			body.Input != "hi" || body.MaxOutputTokens != 100 || body.Store == nil || *body.Store {
			t.Errorf("body %+v %v", body, err)
		}
		_, _ = w.Write([]byte(`{"output":[{"type":"reasoning","content":[{"type":"output_text","text":"no"}]},
			{"type":"message","content":[{"type":"output_text","text":"a"},{"type":"refusal","text":"no"},{"type":"output_text","text":"b"}]}],
			"usage":{"input_tokens":10,"output_tokens":7}}`))
	}))
	defer srv.Close()
	got, err := New(srv.URL).Complete(context.Background(), testKey, coding.CompleteRequest{Model: "gpt-x", System: "sys", Prompt: "hi", MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	if got != (coding.CompleteResult{Text: "ab", Model: "gpt-x", InputTokens: 10, OutputTokens: 7}) {
		t.Fatalf("got %+v", got)
	}
}

func TestCompleteErrors(t *testing.T) {
	for _, tc := range []struct {
		status  int
		refused bool
	}{{401, true}, {403, true}, {500, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key ` + testKey + strings.Repeat("y", 400) + `"}}`))
		}))
		_, err := New(srv.URL).Complete(context.Background(), testKey, coding.CompleteRequest{Model: "gpt-x", Prompt: "hi", MaxTokens: 1})
		srv.Close()
		if err == nil || errors.Is(err, coding.ErrKeyRefused) != tc.refused || strings.Contains(err.Error(), testKey) {
			t.Fatalf("%d: %v", tc.status, err)
		}
		if !tc.refused && (!strings.Contains(err.Error(), "500") || len(err.Error()) > 400) {
			t.Fatalf("%d: %v", tc.status, err)
		}
	}
}
