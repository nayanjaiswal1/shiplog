package coding

import "context"

// Milestone 7 (openspec/changes/m7/contracts.md §3.3): "Draft it for me"
// asks the provider of a coding agent for one answer, from the API, without
// a container or the runner. Only the draft uses it.

// Completer is implemented by the Agent of every provider in agents.All().
// It sends one request to the agent's Upstream().BaseURL with key and
// nothing else; it never retries and never logs the key or the prompt.
type Completer interface {
	// Complete returns the model's text answer. A refused key is
	// ErrKeyRefused; any other provider failure is a wrapped error whose
	// message never contains the key.
	Complete(ctx context.Context, key string, req CompleteRequest) (CompleteResult, error)
}

// MaxCompleteOutput bounds CompleteRequest.MaxTokens.
const MaxCompleteOutput = 16000

// CompleteRequest is one prompt.
type CompleteRequest struct {
	Model     string // required; checked by the caller against the key's models
	System    string // instructions, may be ""
	Prompt    string // the user turn
	MaxTokens int    // 1..MaxCompleteOutput
}

// CompleteResult is the answer and what it cost, as the provider reported
// it (Anthropic: usage.input_tokens + cache tokens, usage.output_tokens;
// OpenAI Responses: usage.input_tokens, usage.output_tokens).
type CompleteResult struct {
	Text         string
	Model        string // the model the provider says answered; the request's when absent
	InputTokens  int64
	OutputTokens int64
}
