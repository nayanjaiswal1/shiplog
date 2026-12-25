package claude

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

// Complete implements coding.Completer with one POST /v1/messages.
func (a *Agent) Complete(ctx context.Context, key string, r coding.CompleteRequest) (coding.CompleteResult, error) {
	if key == "" || !coding.ValidModel(r.Model) || r.Prompt == "" || r.MaxTokens < 1 || r.MaxTokens > coding.MaxCompleteOutput {
		return coding.CompleteResult{}, fmt.Errorf("claude: complete: bad request")
	}
	body, err := json.Marshal(map[string]any{
		"model":      r.Model,
		"max_tokens": r.MaxTokens,
		"system":     r.System,
		"messages":   []map[string]string{{"role": "user", "content": r.Prompt}},
	})
	if err != nil {
		return coding.CompleteResult{}, fmt.Errorf("claude: complete: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return coding.CompleteResult{}, fmt.Errorf("claude: complete: %w", err)
	}
	req.Header.Set("x-api-key", key)
	req.Header.Set("anthropic-version", apiVersion)
	req.Header.Set("content-type", "application/json")
	resp, err := completeClient.Do(req)
	if err != nil {
		// *url.Error carries the URL only; the key is in a header.
		return coding.CompleteResult{}, fmt.Errorf("claude: complete: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return coding.CompleteResult{}, fmt.Errorf("claude: complete: read answer: %w", err)
	}
	var out struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage usage `json:"usage"`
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
		return coding.CompleteResult{}, fmt.Errorf("claude: complete: anthropic answered %d: %s", resp.StatusCode, coding.Cut(strings.ReplaceAll(msg, key, "[key]"), 300))
	case jsonErr != nil:
		return coding.CompleteResult{}, fmt.Errorf("claude: complete: decode answer: %w", jsonErr)
	}
	var text strings.Builder
	for _, b := range out.Content {
		if b.Type == "text" {
			text.WriteString(b.Text)
		}
	}
	res := coding.CompleteResult{
		Text:         text.String(),
		Model:        out.Model,
		InputTokens:  out.Usage.InputTokens + out.Usage.CacheWriteTokens + out.Usage.CacheReadTokens,
		OutputTokens: out.Usage.OutputTokens,
	}
	if res.Model == "" {
		res.Model = r.Model
	}
	return res, nil
}
