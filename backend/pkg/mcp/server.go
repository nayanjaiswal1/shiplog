// Package mcp serves the Model Context Protocol over its Streamable HTTP
// transport, stateless: one POST endpoint answering initialize, tools/list,
// tools/call, prompts/list and prompts/get. Every request carries its own
// bearer token, so no Mcp-Session-Id or SSE stream is needed. Adapted from
// MindForge's internal/mcpconnect transport.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
)

// ErrInvalidToken is returned by Authenticate for a missing/unknown/revoked token.
var ErrInvalidToken = errors.New("mcp: invalid token")

// ToolError is an error whose message is safe to show the model (bad
// argument, not found). Any other error is logged and reported generically.
type ToolError struct{ Msg string }

func (e *ToolError) Error() string { return e.Msg }

// Errorf builds a ToolError.
func Errorf(msg string) error { return &ToolError{Msg: msg} }

// Tool is one callable tool. Call returns a JSON-marshalable result.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
	Call        func(ctx context.Context, subject string, args json.RawMessage) (any, error)
}

// PromptArg describes one prompt argument.
type PromptArg struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

// Prompt is a reusable instruction the client can offer as a slash command.
type Prompt struct {
	Name        string
	Description string
	Arguments   []PromptArg
	Render      func(args map[string]string) string
}

// Server is an http.Handler for POST /mcp.
type Server struct {
	Name         string
	Version      string
	Instructions string
	Tools        []Tool
	Prompts      []Prompt
	// Authenticate maps a bearer token to the caller's subject (user id).
	Authenticate func(ctx context.Context, token string) (string, error)
}

var supportedVersions = []string{"2025-06-18", "2025-03-26"}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

const (
	codeParse          = -32700
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		s.unauthorized(w)
		return
	}
	subject, err := s.Authenticate(r.Context(), token)
	if errors.Is(err, ErrInvalidToken) {
		s.unauthorized(w)
		return
	}
	if err != nil {
		// A transient failure must not read as invalid_token: clients would
		// discard a good token.
		slog.Error("mcp: authenticate", "error", err)
		http.Error(w, "temporarily unable to verify token", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPC(w, rpcResponse{Error: &rpcError{codeParse, "Parse error"}})
		return
	}
	if len(req.ID) == 0 { // notification: no response body
		w.WriteHeader(http.StatusAccepted)
		return
	}
	resp := rpcResponse{ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = s.initialize(req.Params)
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = s.toolsList()
	case "tools/call":
		resp.Result, resp.Error = s.toolsCall(r.Context(), subject, req.Params)
	case "prompts/list":
		resp.Result = s.promptsList()
	case "prompts/get":
		resp.Result, resp.Error = s.promptsGet(req.Params)
	default:
		resp.Error = &rpcError{codeMethodNotFound, "Method not found: " + req.Method}
	}
	writeRPC(w, resp)
}

func (s *Server) unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="`+s.Name+`"`)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"invalid_token","error_description":"Missing, invalid or revoked bearer token."}`))
}

func (s *Server) initialize(params json.RawMessage) map[string]any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := supportedVersions[0]
	if slices.Contains(supportedVersions, p.ProtocolVersion) {
		version = p.ProtocolVersion
	}
	caps := map[string]any{"tools": map[string]any{}}
	if len(s.Prompts) > 0 {
		caps["prompts"] = map[string]any{}
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    caps,
		"instructions":    s.Instructions,
		"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
	}
}

func (s *Server) toolsList() map[string]any {
	defs := make([]map[string]any, 0, len(s.Tools))
	for _, t := range s.Tools {
		defs = append(defs, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema})
	}
	return map[string]any{"tools": defs}
}

func (s *Server) toolsCall(ctx context.Context, subject string, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{codeInvalidParams, "Invalid params"}
	}
	i := slices.IndexFunc(s.Tools, func(t Tool) bool { return t.Name == p.Name })
	if i < 0 {
		return nil, &rpcError{codeInvalidParams, "Unknown tool: " + p.Name}
	}
	if len(p.Arguments) == 0 {
		p.Arguments = json.RawMessage(`{}`)
	}
	out, err := s.Tools[i].Call(ctx, subject, p.Arguments)
	if err != nil {
		// Tool failures are results with isError, not JSON-RPC errors (spec).
		msg := "Internal error"
		var te *ToolError
		if errors.As(err, &te) {
			msg = te.Msg
		} else {
			slog.Error("mcp: tool failed", "tool", p.Name, "error", err)
		}
		return map[string]any{"content": []map[string]any{{"type": "text", "text": msg}}, "isError": true}, nil
	}
	text, err := json.Marshal(out)
	if err != nil {
		return nil, &rpcError{codeInternal, "Internal error"}
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(text)}},
		"structuredContent": out,
	}, nil
}

func (s *Server) promptsList() map[string]any {
	defs := make([]map[string]any, 0, len(s.Prompts))
	for _, p := range s.Prompts {
		defs = append(defs, map[string]any{"name": p.Name, "description": p.Description, "arguments": p.Arguments})
	}
	return map[string]any{"prompts": defs}
}

func (s *Server) promptsGet(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{codeInvalidParams, "Invalid params"}
	}
	i := slices.IndexFunc(s.Prompts, func(x Prompt) bool { return x.Name == p.Name })
	if i < 0 {
		return nil, &rpcError{codeInvalidParams, "Unknown prompt: " + p.Name}
	}
	prompt := s.Prompts[i]
	for _, a := range prompt.Arguments {
		if a.Required && strings.TrimSpace(p.Arguments[a.Name]) == "" {
			return nil, &rpcError{codeInvalidParams, "Missing argument: " + a.Name}
		}
	}
	return map[string]any{
		"description": prompt.Description,
		"messages": []map[string]any{{
			"role":    "user",
			"content": map[string]any{"type": "text", "text": prompt.Render(p.Arguments)},
		}},
	}, nil
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	resp.JSONRPC = "2.0"
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		slog.Error("mcp: write response", "error", err)
	}
}
