package runner

import (
	"errors"
	"os"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// A task that failed before it was ever ready is removed and gives its slot
// back; claimed again, it starts afresh.
func TestReleaseFailedTask(t *testing.T) {
	r, api, rt := setup(t, repo(t, goodYAML))
	rt.goneAt = 2
	ctx := testCtx(t)
	feed(t, r, ctx, pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 1, hash(goodYAML)))
	eventually(t, "failed", func() bool { s := api.states(); return len(s) > 0 && s[len(s)-1] == "failed" })
	idle(t, r)
	why := api.last().Detail

	// Not told to release it (it was ready before): kept.
	failed := pollTask(runnerapi.StateFailed, runnerapi.DesiredRunning, 1, hash(goodYAML))
	feed(t, r, ctx, failed)
	if len(rt.deletes) != 0 {
		t.Fatal("deleted a failed task it was not told to release")
	}

	failed.Release = true
	feed(t, r, ctx, failed)
	eventually(t, "released", func() bool { return api.last().ReleasedGen == 1 })
	idle(t, r)
	if rep := api.last(); rep.State != "failed" || rep.Detail != why || len(rt.deletes) != 2 {
		t.Fatalf("release %+v after %d deletes", rep, len(rt.deletes))
	}
	if _, err := os.Stat(r.cache.path(taskID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("code kept: %v", err)
	}
	// An answer made before the release arrives late: nothing more happens.
	feed(t, r, ctx, failed)
	if len(rt.deletes) != 2 {
		t.Fatal("released twice")
	}

	rt.mu.Lock()
	rt.ready = true
	rt.mu.Unlock()
	feed(t, r, ctx, pollTask(runnerapi.StateQueued, runnerapi.DesiredRunning, 2, hash(goodYAML)))
	eventually(t, "ready again", func() bool { return api.last().State == "ready" })
}
