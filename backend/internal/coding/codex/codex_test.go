package codex

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/codingtest"
)

const session = "0199a213-81c0-7800-8aa1-bbab2a035a53"

func TestContract(t *testing.T) {
	out, err := os.ReadFile("testdata/turn.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	codingtest.Run(t, func(base string) coding.Agent { return New(base) }, codingtest.Recording{
		Output: out, Session: session, EditedPath: "frontend/app/page.tsx",
	})
}

func TestCommand(t *testing.T) {
	a := New("")
	first, err := a.Command(coding.Turn{Prompt: "fix it", Model: "gpt-5-codex", Note: "rules"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"codex", "exec", "--json", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox", "-m", "gpt-5-codex", "-"}
	if !slices.Equal(first.Args, want) {
		t.Fatalf("args %v", first.Args)
	}
	if first.Stdin != "<shiplog-instructions>\nrules\n</shiplog-instructions>\n\nfix it" {
		t.Fatalf("stdin %q", first.Stdin)
	}
	next, err := a.Command(coding.Turn{Prompt: "fix it", Session: session, Note: "rules"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(next.Args[len(next.Args)-3:], []string{"resume", session, "-"}) || next.Stdin != "fix it" {
		t.Fatalf("resume %v %q", next.Args, next.Stdin)
	}
	for _, arg := range append(first.Args, next.Args...) {
		if strings.Contains(arg, "fix it") || strings.Contains(arg, "rules") {
			t.Fatalf("prompt or note in argv: %v", arg)
		}
	}
}

func TestParse(t *testing.T) {
	a := New("")
	for name, tc := range map[string]struct {
		line string
		want []coding.Event
	}{
		"failed command": {`{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"false","aggregated_output":"x","exit_code":1,"status":"completed"}}`,
			[]coding.Event{{Kind: coding.KindToolFinished, ToolID: "i1", Output: "x", Failed: true}}},
		"failed patch changes nothing": {`{"type":"item.completed","item":{"id":"i2","type":"file_change","changes":[{"path":"/code/a.go","kind":"add"}],"status":"failed"}}`,
			[]coding.Event{{Kind: coding.KindToolStarted, Tool: "apply_patch", ToolID: "i2", Input: `{"changes":[{"path":"/code/a.go","kind":"add"}]}`},
				{Kind: coding.KindToolFinished, ToolID: "i2", Output: "add a.go", Failed: true}}},
		"mcp started": {`{"type":"item.started","item":{"id":"i3","type":"mcp_tool_call","server":"docs","tool":"search","arguments":{"q":"x"},"status":"in_progress"}}`,
			[]coding.Event{{Kind: coding.KindToolStarted, Tool: "docs/search", ToolID: "i3", Input: `{"q":"x"}`}}},
		"mcp failed": {`{"type":"item.completed","item":{"id":"i3","type":"mcp_tool_call","server":"docs","tool":"search","error":{"message":"down"},"status":"failed"}}`,
			[]coding.Event{{Kind: coding.KindToolFinished, ToolID: "i3", Output: "down", Failed: true}}},
		"web search": {`{"type":"item.completed","item":{"id":"i4","type":"web_search","query":"go 1.25"}}`,
			[]coding.Event{{Kind: coding.KindToolStarted, Tool: "web_search", ToolID: "i4", Input: `{"query":"go 1.25"}`}, {Kind: coding.KindToolFinished, ToolID: "i4"}}},
		"turn failed": {`{"type":"turn.failed","error":{"message":"rate limited"}}`,
			[]coding.Event{{Kind: coding.KindTurnFinished, Failed: true, Text: "rate limited"}}},
		"error": {`{"type":"error","message":"stream disconnected"}`,
			[]coding.Event{{Kind: coding.KindError, Text: "stream disconnected"}}},
		"todo list is raw": {`{"type":"item.updated","item":{"id":"i5","type":"todo_list","items":[]}}`,
			[]coding.Event{{Kind: coding.KindRaw, Text: `{"type":"item.updated","item":{"id":"i5","type":"todo_list","items":[]}}`}}},
	} {
		if got := a.Parse([]byte(tc.line)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	got := a.Parse([]byte(`{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":80,"output_tokens":5}}`))
	if len(got) != 1 || *got[0].Usage != (coding.Usage{InputTokens: 100, CacheReadTokens: 80, OutputTokens: 5}) {
		t.Fatalf("usage %+v", got)
	}
}
