package claude

import (
	"os"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding/codingtest"
)

// ponytail: testdata/turn.jsonl follows the documented stream-json shape of
// Claude Code 2.1.x; re-record it from the pinned CLI (contracts.md §3) when
// the version in deploy/agent/Dockerfile changes.
func TestContract(t *testing.T) {
	out, err := os.ReadFile("testdata/turn.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	codingtest.Run(t, func(base string) coding.Agent { return New(base) }, codingtest.Recording{
		Output: out, Session: "0b6f3c2a-5d1e-4c8e-9a7b-2f4e6d8c1a3b", EditedPath: "frontend/app/page.tsx",
	})
}

func TestFailedResult(t *testing.T) {
	got := New("").Parse([]byte(`{"type":"result","subtype":"error_max_turns","is_error":true,"session_id":"s1"}`))
	if len(got) != 1 || got[0].Kind != coding.KindTurnFinished || !got[0].Failed || got[0].Text != "error_max_turns" {
		t.Fatalf("got %+v", got)
	}
}
