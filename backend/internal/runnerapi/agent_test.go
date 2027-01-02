package runnerapi

import "testing"

func TestValidMessageReport(t *testing.T) {
	good := []MessageReport{{}, {Status: MessageRunning, Session: "abc-1"}, {Status: MessageFailed, Reason: ReasonLimit}, {Status: MessageFailed, Reason: ReasonKey}, {Status: MessageDone}}
	for _, r := range good {
		if !ValidMessageReport(r) {
			t.Errorf("refused %+v", r)
		}
	}
	bad := []MessageReport{{Status: MessageQueued}, {Status: MessageStopped}, {Status: MessageDone, Reason: ReasonLimit}, {Status: MessageFailed, Reason: "other"}, {Session: "a b"}, {Events: make([]AgentEvent, MaxAgentEvents+1)}}
	for _, r := range bad {
		if ValidMessageReport(r) {
			t.Errorf("accepted %+v", r.Status)
		}
	}
}
