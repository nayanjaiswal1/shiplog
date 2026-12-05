package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
)

// AnthropicProvider runs Claude with its native browser toolset.
type AnthropicProvider struct {
	Client anthropic.Client
	Model  string
	Effort anthropic.OutputConfigEffort
}

func (p *AnthropicProvider) Name() string { return "anthropic:" + p.Model }

func (p *AnthropicProvider) New() Conversation { return &anthropicConv{p: p} }

func (p *AnthropicProvider) Complete(ctx context.Context, system, prompt string) (string, error) {
	stream := p.Client.Messages.NewStreaming(ctx, anthropic.MessageNewParams{
		Model:        anthropic.Model(p.Model),
		MaxTokens:    32000,
		System:       []anthropic.TextBlockParam{{Text: system}},
		Messages:     []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(prompt))},
		OutputConfig: anthropic.OutputConfigParam{Effort: p.Effort},
	})
	var msg anthropic.Message
	for stream.Next() {
		if err := msg.Accumulate(stream.Current()); err != nil {
			return "", fmt.Errorf("read model stream: %w", err)
		}
	}
	if err := stream.Err(); err != nil {
		return "", fmt.Errorf("model call failed: %w", err)
	}
	switch msg.StopReason {
	case anthropic.StopReasonRefusal:
		return "", ErrRefused
	case anthropic.StopReasonMaxTokens, anthropic.StopReasonModelContextWindowExceeded:
		return "", ErrTooLong
	}
	var text []string
	for _, b := range msg.Content {
		if b.Type == "text" {
			text = append(text, b.Text)
		}
	}
	return strings.TrimSpace(strings.Join(text, "")), nil
}

type anthropicConv struct {
	p        *AnthropicProvider
	messages []anthropic.MessageParam
}

func (c *anthropicConv) AddUser(text string) {
	c.messages = append(c.messages, anthropic.NewUserMessage(anthropic.NewTextBlock(text)))
}

func (c *anthropicConv) tools() []anthropic.ToolUnionParam {
	off := func() param.Opt[bool] { return param.NewOpt(false) }
	tools := []anthropic.ToolUnionParam{{OfBrowserToolset20260801: &anthropic.BrowserToolset20260801Param{
		Configs: anthropic.BrowserToolsetConfigsParam{
			// One tab per session; no script execution, uploads, or log reads.
			NewTab:         anthropic.BrowserNewTabConfigParam{Enabled: off()},
			SwitchTab:      anthropic.BrowserSwitchTabConfigParam{Enabled: off()},
			CloseTab:       anthropic.BrowserCloseTabConfigParam{Enabled: off()},
			ListTabs:       anthropic.BrowserListTabsConfigParam{Enabled: off()},
			JavascriptExec: anthropic.BrowserJavascriptExecConfigParam{Enabled: off()},
			FileUpload:     anthropic.BrowserFileUploadConfigParam{Enabled: off()},
			ReadConsole:    anthropic.BrowserReadConsoleConfigParam{Enabled: off()},
			ReadNetwork:    anthropic.BrowserReadNetworkConfigParam{Enabled: off()},
			HoldKey:        anthropic.BrowserHoldKeyConfigParam{Enabled: off()},
		},
	}}}
	for _, t := range shiplogTools {
		props, _ := t.Schema["properties"].(map[string]any)
		req, _ := t.Schema["required"].([]string)
		tools = append(tools, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name: t.Name, Description: anthropic.String(t.Description),
			InputSchema: anthropic.ToolInputSchemaParam{Properties: props, Required: req},
		}})
	}
	return tools
}

func (c *anthropicConv) Next(ctx context.Context) (Reply, error) {
	c.trimImages()
	for {
		stream := c.p.Client.Messages.NewStreaming(ctx, anthropic.MessageNewParams{
			Model:        anthropic.Model(c.p.Model),
			MaxTokens:    16000,
			System:       []anthropic.TextBlockParam{{Text: systemPrompt}},
			Messages:     c.messages,
			Tools:        c.tools(),
			Thinking:     anthropic.ThinkingConfigParamUnion{OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{}},
			OutputConfig: anthropic.OutputConfigParam{Effort: c.p.Effort},
			CacheControl: anthropic.CacheControlEphemeralParam{},
		})
		var msg anthropic.Message
		for stream.Next() {
			if err := msg.Accumulate(stream.Current()); err != nil {
				return Reply{}, fmt.Errorf("read model stream: %w", err)
			}
		}
		if err := stream.Err(); err != nil {
			return Reply{}, fmt.Errorf("model call failed: %w", err)
		}
		r := Reply{Tokens: msg.Usage.InputTokens + msg.Usage.OutputTokens + msg.Usage.CacheCreationInputTokens + msg.Usage.CacheReadInputTokens}
		switch msg.StopReason {
		case anthropic.StopReasonRefusal:
			return r, ErrRefused
		case anthropic.StopReasonMaxTokens, anthropic.StopReasonModelContextWindowExceeded:
			return r, ErrTooLong
		}
		c.messages = append(c.messages, msg.ToParam())
		if msg.StopReason == anthropic.StopReasonPauseTurn {
			continue
		}
		var text []string
		for _, b := range msg.Content {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					text = append(text, b.Text)
				}
			case "tool_use":
				r.Calls = append(r.Calls, ToolCall{ID: b.ID, Name: b.Name, Input: b.Input, Browser: b.ToolsetName == "browser"})
			}
		}
		r.Text = strings.Join(text, "\n\n")
		return r, nil
	}
}

func (c *anthropicConv) AddResults(outs []ToolOutput) {
	var blocks []anthropic.ContentBlockParamUnion
	for _, o := range outs {
		r := anthropic.ToolResultBlockParam{ToolUseID: o.Call.ID}
		if o.IsError {
			r.IsError = anthropic.Bool(true)
		}
		if o.Text != "" {
			r.Content = append(r.Content, anthropic.ToolResultBlockParamContentUnion{OfText: &anthropic.TextBlockParam{Text: o.Text}})
		}
		if o.Image != "" {
			r.Content = append(r.Content, anthropic.ToolResultBlockParamContentUnion{OfImage: &anthropic.ImageBlockParam{
				Source: anthropic.ImageBlockParamSourceUnion{OfBase64: &anthropic.Base64ImageSourceParam{MediaType: anthropic.Base64ImageSourceMediaTypeImagePNG, Data: o.Image}},
			}})
		}
		if o.Call.Browser {
			r.ToolsetName = anthropic.String("browser")
			if o.URL != "" {
				r.Content = append(r.Content, anthropic.ToolResultBlockParamContentUnion{OfBrowserState: &anthropic.BrowserStateBlockParam{
					Tabs: []anthropic.BrowserStateTabEntryParam{{TabID: "1", Title: o.Title, URL: o.URL, Active: anthropic.Bool(true)}},
				}})
			}
		}
		if len(r.Content) == 0 {
			r.Content = append(r.Content, anthropic.ToolResultBlockParamContentUnion{OfText: &anthropic.TextBlockParam{Text: "Done"}})
		}
		blocks = append(blocks, anthropic.ContentBlockParamUnion{OfToolResult: &r})
	}
	c.messages = append(c.messages, anthropic.NewUserMessage(blocks...))
}

// trimImages keeps the last three screenshots; older ones become a note. It
// trims only past six so the prompt-cache prefix stays stable between trims.
func (c *anthropicConv) trimImages() {
	type loc struct{ m, c, k int }
	var imgs []loc
	for m, msg := range c.messages {
		if msg.OfUser == nil {
			continue
		}
		for ci, cb := range msg.OfUser.Content {
			if cb.OfToolResult == nil {
				continue
			}
			for k, rc := range cb.OfToolResult.Content {
				if rc.OfImage != nil {
					imgs = append(imgs, loc{m, ci, k})
				}
			}
		}
	}
	if len(imgs) <= 6 {
		return
	}
	for _, l := range imgs[:len(imgs)-3] {
		c.messages[l.m].OfUser.Content[l.c].OfToolResult.Content[l.k] = anthropic.ToolResultBlockParamContentUnion{
			OfText: &anthropic.TextBlockParam{Text: "[older screenshot removed]"},
		}
	}
}
