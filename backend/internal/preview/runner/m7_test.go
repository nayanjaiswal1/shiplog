package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Every poll carries the checks: pending before CheckIsolation ran, failed
// with a cut detail while it fails, ok once it passes; data is skipped
// without shared servers.
func TestPollSendsChecks(t *testing.T) {
	r, api, rt := setup(t, nil)
	r.rt, r.instance, r.checked = nil, "", false
	// 300 two-byte characters plus a NUL: 601 bytes, cut inside a character.
	long := "x" + strings.Repeat("é", 300) + "\x00"
	rt.isoErrs = []error{errors.New(long)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	eventually(t, "a poll with isolation ok", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		return len(api.polls) > 0 && api.polls[len(api.polls)-1].Checks.Isolation.Status == runnerapi.CheckOK
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if c := api.polls[0].Checks; c.Isolation != (runnerapi.CheckResult{Status: runnerapi.CheckPending}) || c.Data.Status != runnerapi.CheckSkipped {
		t.Fatalf("first poll checks %+v", c)
	}
	iso := api.polls[1].Checks.Isolation
	if iso.Status != runnerapi.CheckFailed || len(iso.Detail) != runnerapi.MaxCheckDetail-1 || !utf8.ValidString(iso.Detail) || !strings.HasPrefix(long, iso.Detail) {
		t.Fatalf("failed check %q (%d bytes)", iso.Status, len(iso.Detail))
	}
	for i, p := range api.polls {
		if !runnerapi.ValidChecks(p.Checks) || p.Checks.Data.Status != runnerapi.CheckSkipped {
			t.Fatalf("poll %d checks %+v", i+1, p.Checks)
		}
	}
}

func TestDataCheckReported(t *testing.T) {
	r, _, _, _, _ := dataRunner(t, withPostgres)
	r.checked = false
	if got := r.pollRequest(0, 0).Checks.Data.Status; got != runnerapi.CheckPending {
		t.Fatalf("before the check: %q", got)
	}
	r.checked = true
	if got := r.pollRequest(5, 1).Checks.Data; got != (runnerapi.CheckResult{Status: runnerapi.CheckOK}) {
		t.Fatalf("passed: %+v", got)
	}
	r.dataErr = errors.New("shared MinIO: connection refused")
	got := r.pollRequest(5, 1).Checks.Data
	if got.Status != runnerapi.CheckFailed || got.Detail != "shared MinIO: connection refused" {
		t.Fatalf("failed: %+v", got)
	}
	// Isolation is reported on its own.
	if iso := r.pollRequest(5, 1).Checks.Isolation; iso.Status != runnerapi.CheckOK {
		t.Fatalf("isolation %+v", iso)
	}
}
