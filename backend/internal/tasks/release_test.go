package tasks

import (
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// A task that fails before it was ever ready leaves its runner, so the next
// one starts; a change of the project queues it again.
func TestFailedTaskReleasesItsSlot(t *testing.T) {
	e := setup(t)
	a, _ := e.runner(t, e.owner, "a")
	first, second := e.create(t, e.owner, e.alice, ""), e.create(t, e.owner, e.alice, "")
	cfg := config("version: 1")
	e.poll(t, a, 1)
	e.report(t, a, first, runnerapi.StateReport{State: "needs_approval", Config: cfg})
	e.report(t, a, first, runnerapi.StateReport{State: "failed", Detail: "no secret"})
	got := e.poll(t, a, 1).Tasks
	if len(got) != 1 || got[0].ID != first || !got[0].Release {
		t.Fatalf("failed task: %+v", got)
	}

	e.report(t, a, first, runnerapi.StateReport{State: "failed", Detail: "no secret", ReleasedGen: got[0].Generation})
	if d := e.detail(t, first); d.State != "failed" || d.Detail != "no secret" || d.Runner != nil {
		t.Fatalf("released: %+v", d)
	}
	if got := e.poll(t, a, 1).Tasks; len(got) != 1 || got[0].ID != second {
		t.Fatalf("the next task did not get the slot: %+v", got)
	}

	// Approving the config wakes it: queued, not running beside the other.
	if err := e.s.Approve(e.ctx, e.owner, e.alice, "app", cfg.SHA256); err != nil {
		t.Fatal(err)
	}
	if d := e.detail(t, first); d.State != "queued" || d.Detail != "" {
		t.Fatalf("after a change: %+v", d)
	}
	if got := e.poll(t, a, 1).Tasks; len(got) != 1 || got[0].ID != second {
		t.Fatalf("over capacity: %+v", got)
	}

	// Changed between the failure and the release: queued at once.
	e.report(t, a, second, runnerapi.StateReport{State: "failed"})
	gen := generation(t, e, second)
	e.report(t, a, second, runnerapi.StateReport{State: "failed", ReleasedGen: gen - 1})
	if d := e.detail(t, second); d.State != "queued" || d.Runner != nil {
		t.Fatalf("changed while released: %+v", d)
	}

	// Once ready, a failure keeps the slot: its files may hold work.
	got = e.poll(t, a, 1).Tasks
	if len(got) != 1 || got[0].ID != first {
		t.Fatalf("retry: %+v", got)
	}
	e.report(t, a, first, runnerapi.StateReport{State: "ready"})
	e.report(t, a, first, runnerapi.StateReport{State: "failed"})
	if got := e.poll(t, a, 1).Tasks; got[0].Release {
		t.Fatal("told to release a task that was ready")
	}
	e.report(t, a, first, runnerapi.StateReport{State: "failed", ReleasedGen: got[0].Generation})
	if d := e.detail(t, first); d.Runner == nil {
		t.Fatal("released a task that was ready")
	}
}
