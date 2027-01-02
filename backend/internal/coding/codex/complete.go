package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
)

var _ coding.Completer = (*Agent)(nil)

// completeClient has no fixed timeout: the caller's context bounds a
// completion (a draft waits far longer than Check's 15 s).
var completeClient = &http.Client{}

// maxAnswer bounds the bytes read from the provider.
const maxAnswer = 4 << 20

// Complete implements coding.Completer with one POST /v1/responses.
func (a *Agent) Complete(ctx context.Context, key string, r coding.CompleteRequest) (coding.CompleteResult, error) {
	if key == "" || !coding.ValidModel(r.Model) || r.Prompt == "" || r.MaxTokens < 1 || r.MaxTokens > coding.MaxCompleteOutput {
		return coding.CompleteResult{}, fmt.Errorf("codex: complete: bad request")
	}
	body, err := json.Marshal(map[string]any{
		"model":             r.Model,
		"instructions":      r.System,
		"input":             r.Prompt,
		"max_output_tokens": r.MaxTokens,
		"store":             false,
	})
	if err != nil {
		return coding.CompleteResult{}, fmt.Errorf("codex: complete: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/responses", bytes.NewReader(body))
	if err != nil {
		return coding.CompleteResult{}, fmt.Errorf("codex: complete: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := completeClient.Do(req)
	if err != nil {
		// *url.Error carries the URL only; the key is in a header.
		return coding.CompleteResult{}, fmt.Errorf("codex: complete: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return coding.CompleteResult{}, fmt.Errorf("codex: complete: read answer: %w", err)
	}
	var out struct {
		Model  string `json:"model"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	jsonErr := json.Unmarshal(raw, &out)
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return coding.CompleteResult{}, coding.ErrKeyRefused
	case resp.StatusCode/100 != 2:
		msg := ""
		if out.Error != nil {
			msg = out.Error.Message
		}
		return coding.CompleteResult{}, fmt.Errorf("codex: complete: openai answered %d: %s", resp.StatusCode, coding.Cut(strings.ReplaceAll(msg, key, "[key]"), 300))
	case jsonErr != nil:
		return coding.CompleteResult{}, fmt.Errorf("codex: complete: decode answer: %w", jsonErr)
	}
	var text strings.Builder
	for _, o := range out.Output {
		if o.Type != "message" {
			continue
		}
		for _, c := range o.Content {
			if c.Type == "output_text" {
				text.WriteString(c.Text)
			}
		}
	}
	res := coding.CompleteResult{Text: text.String(), Model: out.Model, InputTokens: out.Usage.InputTokens, OutputTokens: out.Usage.OutputTokens}
	if res.Model == "" {
		res.Model = r.Model
	}
	return res, nil
}
