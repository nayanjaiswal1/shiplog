package runner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

const duTimeout = time.Minute

// checkDisk measures a ready task's files once per repair pass (contract
// m3 §6.6): `du -sk /code` in the agent container, or in the first service
// without one. It reports the use, and fails the task (stopping its turn)
// when the files take more than its code volume, DiskMiB/2. An Exec error
// is logged and skipped. Worker only.
func (r *Runner) checkDisk(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, ns string) {
	r.mu.Lock()
	due := r.diskDue[t.ID]
	delete(r.diskDue, t.ID)
	r.mu.Unlock()
	if !due {
		return
	}
	svc := agentService
	if t.Agent == nil {
		if len(ts.services) == 0 {
			return
		}
		svc = ts.services[0].Name
	}
	used, err := du(ctx, rt, ns, svc)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("measure the task's files", "task", t.ID, "service", svc, "error", err)
		}
		return
	}
	limit := t.Settings.DiskMiB / 2
	if used > limit {
		r.turnBusy(t.ID)
		r.fail(ctx, t, ts, fmt.Sprintf("The task's files use %d MiB, more than its %d MiB code volume. Raise disk in its settings or delete files.", used, limit))
		return
	}
	if r.stale(t) {
		return
	}
	if err := r.opt.API.Report(ctx, t.ID, runnerapi.StateReport{State: ts.state, Detail: ts.detail, DiskUsedMiB: &used}); err != nil && ctx.Err() == nil {
		r.log.Warn("report disk use", "task", t.ID, "error", err)
	}
}

// du is the MiB (rounded up) under /code in the service's container.
func du(ctx context.Context, rt runtime.Runtime, ns, svc string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, duTimeout)
	defer cancel()
	var out bytes.Buffer
	// du exits 1 when a file vanishes mid-walk; its total still counts.
	code, err := rt.Exec(ctx, ns, svc, runtime.Exec{
		Command: []string{"du", "-sk", "/code"}, Stdout: &out, Stderr: io.Discard,
	})
	if err != nil {
		return 0, fmt.Errorf("du: %w", err)
	}
	return parseDu(out.String(), code)
}

// parseDu reads `du -sk` output ("<KiB>\t/code") into MiB, rounded up.
func parseDu(out string, code int) (int, error) {
	f := strings.Fields(out)
	if len(f) == 0 {
		return 0, fmt.Errorf("du exited %d with no output", code)
	}
	kib, err := strconv.Atoi(f[0])
	if err != nil || kib < 0 {
		return 0, fmt.Errorf("du exited %d: unexpected output %q", code, cut(out))
	}
	return (kib + 1023) / 1024, nil
}
