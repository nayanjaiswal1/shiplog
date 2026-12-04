package qa

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// model writes and runs the tests. Opus is the default for agentic browser work.
const model = "claude-opus-5-5"

// passwordPlaceholder is what the agent types for the test-account password;
// the real value is substituted here, only on the project's own origin.
const passwordPlaceholder = "{{password}}"

// Step is one action the agent took, as shown in the test log.
type Step struct {
	Action string `json:"action"`
	Detail string `json:"detail"`
	Error  string `json:"error,omitempty"`
}

// Why an agent stopped without calling its finishing tool.
const (
	stopRefused    = "Claude declined to continue this task."
	stopOutOfSteps = "Ran out of steps before finishing."
	stopNoFinish   = "Stopped without reporting a result."
	stopTooLong    = "A response hit the output limit."
)

type agentInput struct {
	system   string
	prompt   string
	final    anthropic.BetaToolParam // calling it ends the loop; its input is the result
	maxSteps int
	page     *Page
	origin   string // scheme://host of the site under test
	password string
	// history continues an earlier conversation (chat); prompt is appended to it.
	history []anthropic.BetaMessageParam
	// carry are tool results owed from the previous turn, sent with prompt.
	carry  []anthropic.BetaContentBlockParamUnion
	onStep func(Step) // optional progress callback
}

type agentOutcome struct {
	final   json.RawMessage // nil when the agent stopped without finishing
	stopped string          // one of the stop* messages when final is nil
	steps   []Step
	inTok   int64
	outTok  int64
	// history and carry let a chat continue: carry answers the tool calls of
	// the last response and goes out with the next user message.
	history []anthropic.BetaMessageParam
	carry   []anthropic.BetaContentBlockParamUnion
}

func schema(props map[string]any, required ...string) anthropic.BetaToolInputSchemaParam {
	return anthropic.BetaToolInputSchemaParam{Properties: props, Required: required}
}

var intentProp = map[string]any{"type": "string", "description": "What this step is for, in a few words. Shown in the test log."}

func browserTools() []anthropic.BetaToolUnionParam {
	el := map[string]any{"type": "integer", "description": "Element number from the latest page snapshot."}
	defs := []anthropic.BetaToolParam{
		{Name: "navigate", Description: anthropic.String("Open a URL. Returns a snapshot of the new page."),
			InputSchema: schema(map[string]any{"url": map[string]any{"type": "string"}, "intent": intentProp}, "url", "intent")},
		{Name: "click", Description: anthropic.String("Click an element. Returns a snapshot of the page afterwards."),
			InputSchema: schema(map[string]any{"element": el, "intent": intentProp}, "element", "intent")},
		{Name: "type", Description: anthropic.String("Replace the text of an input or textarea, optionally pressing Enter after. For the test account password type exactly " + passwordPlaceholder + "."),
			InputSchema: schema(map[string]any{"element": el, "text": map[string]any{"type": "string"}, "submit": map[string]any{"type": "boolean", "description": "Press Enter after typing."}, "intent": intentProp}, "element", "text", "intent")},
		{Name: "select", Description: anthropic.String("Choose an option of a <select> by its value or visible label."),
			InputSchema: schema(map[string]any{"element": el, "value": map[string]any{"type": "string"}, "intent": intentProp}, "element", "value", "intent")},
		{Name: "back", Description: anthropic.String("Go back one page in history."),
			InputSchema: schema(map[string]any{"intent": intentProp}, "intent")},
		{Name: "wait", Description: anthropic.String("Wait for slow content, then snapshot again."),
			InputSchema: schema(map[string]any{"seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 10}, "intent": intentProp}, "seconds", "intent")},
		{Name: "screenshot", Description: anthropic.String("See the page as an image, for layout or visual checks the snapshot text cannot answer."),
			InputSchema: schema(map[string]any{"intent": intentProp}, "intent")},
	}
	out := make([]anthropic.BetaToolUnionParam, len(defs))
	for i := range defs {
		out[i] = anthropic.BetaToolUnionParam{OfTool: &defs[i]}
	}
	return out
}

type actionInput struct {
	URL     string `json:"url"`
	Element int    `json:"element"`
	Text    string `json:"text"`
	Submit  bool   `json:"submit"`
	Value   string `json:"value"`
	Seconds int    `json:"seconds"`
	Intent  string `json:"intent"`
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// act runs one browser tool and returns what to tell the agent.
func (in *agentInput) act(name string, raw []byte) (step Step, image []byte, err error) {
	var a actionInput
	if err := json.Unmarshal(raw, &a); err != nil {
		return Step{Action: name}, nil, errors.New("invalid tool input JSON")
	}
	step = Step{Detail: strings.TrimSpace(a.Intent)}
	switch name {
	case "navigate":
		step.Action = "Open " + a.URL
		err = in.page.Navigate(a.URL)
	case "click":
		step.Action = "Click"
		err = in.page.Click(a.Element)
	case "type":
		step.Action = fmt.Sprintf("Type %q", a.Text)
		if a.Submit {
			step.Action += " and press Enter"
		}
		text := a.Text
		if strings.Contains(text, passwordPlaceholder) {
			if text, err = in.withPassword(text); err != nil {
				break
			}
		}
		err = in.page.Type(a.Element, text, a.Submit)
	case "select":
		step.Action = fmt.Sprintf("Select %q", a.Value)
		err = in.page.Select(a.Element, a.Value)
	case "back":
		step.Action = "Go back"
		err = in.page.Back()
	case "wait":
		step.Action = fmt.Sprintf("Wait %ds", a.Seconds)
		err = sleepCtx(in.page.ctx, time.Duration(min(max(a.Seconds, 1), 10))*time.Second)
	case "screenshot":
		step.Action = "Look at the page"
		image, err = in.page.Screenshot()
	default:
		step.Action = name
		err = fmt.Errorf("unknown tool %q", name)
	}
	return step, image, err
}

// withPassword substitutes the test password, refusing on any other origin so
// a page cannot talk the agent into typing it somewhere else.
func (in *agentInput) withPassword(text string) (string, error) {
	if in.password == "" {
		return "", errors.New("this project has no test account password; report the test as blocked")
	}
	loc, err := in.page.URL()
	if err != nil {
		return "", err
	}
	if originOf(loc) != in.origin {
		return "", fmt.Errorf("the password can only be typed on %s", in.origin)
	}
	return strings.ReplaceAll(text, passwordPlaceholder, in.password), nil
}

func toolResult(id, text string, image []byte, isErr bool) anthropic.BetaContentBlockParamUnion {
	content := []anthropic.BetaToolResultBlockParamContentUnion{{OfText: &anthropic.BetaTextBlockParam{Text: text}}}
	if image != nil {
		content = append(content, anthropic.BetaToolResultBlockParamContentUnion{OfImage: &anthropic.BetaImageBlockParam{
			Source: anthropic.BetaImageBlockParamSourceUnion{OfBase64: &anthropic.BetaBase64ImageSourceParam{
				Data: base64.StdEncoding.EncodeToString(image), MediaType: anthropic.BetaBase64ImageSourceMediaTypeImageJPEG,
			}},
		}})
	}
	return anthropic.BetaContentBlockParamUnion{OfToolResult: &anthropic.BetaToolResultBlockParam{
		ToolUseID: id, Content: content, IsError: anthropic.Bool(isErr),
	}}
}

// runAgent drives Claude through the browser until it calls in.final, runs
// out of steps, or stops. API errors (bad key, rate limit) are returned; the
// caller decides whether the job can go on.
//
// ponytail: every snapshot stays in the history, so a long test re-sends
// them; prompt caching keeps that cheap up to maxSteps. Add context editing
// (clear_tool_uses) if tests need far more steps.
func runAgent(ctx context.Context, client anthropic.Client, in agentInput) (agentOutcome, error) {
	var out agentOutcome
	tools := append(browserTools(), anthropic.BetaToolUnionParam{OfTool: &in.final})
	first := append(append([]anthropic.BetaContentBlockParamUnion{}, in.carry...), anthropic.NewBetaTextBlock(in.prompt))
	msgs := append(append([]anthropic.BetaMessageParam{}, in.history...), anthropic.NewBetaUserMessage(first...))
	nudged := false
	for {
		out.history = msgs
		if len(out.steps) >= in.maxSteps {
			out.stopped = stopOutOfSteps
			return out, nil
		}
		resp, err := client.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
			Model:        model,
			MaxTokens:    16000,
			System:       []anthropic.BetaTextBlockParam{{Text: in.system}},
			Messages:     msgs,
			Tools:        tools,
			OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortMedium},
			// Caches the growing history, so each turn pays full price only for what is new.
			CacheControl: anthropic.BetaCacheControlEphemeralParam{},
			// A safety decline is retried on a fallback model inside the same call.
			Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
			Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
		})
		if err != nil {
			// Drop the unanswered user turn; what it owed goes out with the next message.
			out.history, out.carry = msgs[:len(msgs)-1], msgs[len(msgs)-1].OfUser.Content
			if len(msgs) == len(in.history)+1 {
				out.carry = in.carry // the user's own text is shown to them as failed, not resent
			}
			return out, err
		}
		out.inTok += resp.Usage.InputTokens + resp.Usage.CacheReadInputTokens + resp.Usage.CacheCreationInputTokens
		out.outTok += resp.Usage.OutputTokens
		switch resp.StopReason {
		case anthropic.BetaStopReasonRefusal:
			out.stopped = stopRefused
			return out, nil
		case anthropic.BetaStopReasonMaxTokens:
			out.stopped = stopTooLong
			return out, nil
		}
		msgs = append(msgs, resp.ToParam())

		var results []anthropic.BetaContentBlockParamUnion
		for _, block := range resp.Content {
			tu, ok := block.AsAny().(anthropic.BetaToolUseBlock)
			if !ok {
				continue
			}
			raw := []byte(tu.JSON.Input.Raw())
			if tu.Name == in.final.Name {
				out.final = raw
				results = append(results, toolResult(tu.ID, "Delivered.", nil, false))
				continue
			}
			if out.final != nil {
				results = append(results, toolResult(tu.ID, "Skipped: the task already finished.", nil, true))
				continue
			}
			step, image, actErr := in.act(tu.Name, raw)
			text := "Done."
			if actErr != nil {
				step.Error = actErr.Error()
				text = "Failed: " + actErr.Error()
			}
			out.steps = append(out.steps, step)
			if in.onStep != nil {
				in.onStep(step)
			}
			if tu.Name != "screenshot" {
				snap, err := in.page.Snapshot()
				if err != nil {
					snap = "Could not read the page: " + err.Error()
				}
				text += "\n\n" + snap
			}
			results = append(results, toolResult(tu.ID, text, image, actErr != nil))
		}
		if out.final != nil {
			out.history, out.carry = msgs, results
			return out, nil
		}
		if len(results) == 0 {
			if nudged {
				out.stopped = stopNoFinish
				return out, nil
			}
			nudged = true
			msgs = append(msgs, anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(
				"Keep going with the browser tools, and call "+in.final.Name+" when you are done.")))
			continue
		}
		msgs = append(msgs, anthropic.NewBetaUserMessage(results...))
	}
}
