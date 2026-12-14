package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func call(t *testing.T, s *Server, token, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestServer(t *testing.T) {
	s := &Server{
		Name: "t",
		Authenticate: func(_ context.Context, tok string) (string, error) {
			switch tok {
			case "good":
				return "u1", nil
			case "down":
				return "", errors.New("db down")
			}
			return "", ErrInvalidToken
		},
		Tools: []Tool{
			{Name: "who", Call: func(_ context.Context, sub string, _ json.RawMessage) (any, error) {
				return map[string]string{"subject": sub}, nil
			}},
			{Name: "bad", Call: func(context.Context, string, json.RawMessage) (any, error) { return nil, Errorf("no such tag") }},
			{Name: "boom", Call: func(context.Context, string, json.RawMessage) (any, error) { return nil, errors.New("secret detail") }},
		},
	}
	if rec, _ := call(t, s, "", `{}`); rec.Code != 401 || rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("no token: %d", rec.Code)
	}
	if rec, _ := call(t, s, "down", `{}`); rec.Code != 503 {
		t.Fatalf("auth outage must not look like a bad token: %d", rec.Code)
	}
	_, out := call(t, s, "good", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"who"}}`)
	if sc := out["result"].(map[string]any)["structuredContent"].(map[string]any); sc["subject"] != "u1" {
		t.Fatalf("subject not passed: %v", out)
	}
	_, out = call(t, s, "good", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"bad"}}`)
	if res := out["result"].(map[string]any); res["isError"] != true || !strings.Contains(string(mustJSON(res)), "no such tag") {
		t.Fatalf("tool error: %v", out)
	}
	_, out = call(t, s, "good", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"boom"}}`)
	if strings.Contains(string(mustJSON(out)), "secret detail") {
		t.Fatalf("internal error leaked: %v", out)
	}
	if rec, _ := call(t, s, "good", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); rec.Code != 202 {
		t.Fatalf("notification: %d", rec.Code)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
