package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// The cleanup ledger (design §13, contract m3 §6.4): every namespace,
// shared database, bucket and MinIO login of a task is recorded creating
// before it is made, created after, deleting and deleted as it goes. The
// file is the runner's copy; a flusher sends each change to the API.
//
// ponytail: DataDir is an emptyDir, so the file survives a runner crash but
// not a deleted pod; the API copy and the leftovers list (marks) cover that.
// Upgrade: a small PVC for DataDir.

const ledgerFile = "ledger.json"

// ledgerEntry is one resource of one task.
type ledgerEntry struct {
	TaskID   string             `json:"task_id"`
	Resource runnerapi.Resource `json:"resource"`
	Reported bool               `json:"reported"`
}

type ledger struct {
	path string
	now  func() time.Time

	mu      sync.Mutex
	entries []ledgerEntry
}

// openLedger loads <dir>/ledger.json; a missing file is an empty ledger.
func openLedger(dir string) (*ledger, error) {
	l := &ledger{path: filepath.Join(dir, ledgerFile), now: time.Now, entries: []ledgerEntry{}}
	b, err := os.ReadFile(l.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return l, nil
	case err != nil:
		return nil, fmt.Errorf("read the cleanup ledger: %w", err)
	}
	if err := json.Unmarshal(b, &l.entries); err != nil {
		return nil, fmt.Errorf("read the cleanup ledger %s: %w", l.path, err)
	}
	if l.entries == nil {
		l.entries = []ledgerEntry{}
	}
	return l, nil
}

// save rewrites the file atomically: temp file, fsync, rename. mu held.
func (l *ledger) save() error {
	b, err := json.Marshal(l.entries)
	if err != nil {
		return fmt.Errorf("encode the cleanup ledger: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(l.path), ledgerFile+".*.tmp")
	if err != nil {
		return fmt.Errorf("write the cleanup ledger: %w", err)
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, l.path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write the cleanup ledger: %w", err)
	}
	return nil
}

func (l *ledger) find(taskID, kind, name string) int {
	return slices.IndexFunc(l.entries, func(e ledgerEntry) bool {
		return e.TaskID == taskID && e.Resource.Kind == kind && e.Resource.Name == name
	})
}

// get returns the task's entry for kind and name.
func (l *ledger) get(taskID, kind, name string) (runnerapi.Resource, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if i := l.find(taskID, kind, name); i >= 0 {
		return l.entries[i].Resource, true
	}
	return runnerapi.Resource{}, false
}

// set records a step's state: a success resets attempts and error.
func (l *ledger) set(taskID, kind, name string, shared bool, state string) error {
	return l.update(taskID, kind, name, func(r *runnerapi.Resource) {
		r.Shared, r.State, r.Attempts, r.Error = shared, state, 0, ""
	})
}

// failed counts a failed attempt of the current step and keeps its error;
// the state stays. msg is already redacted.
func (l *ledger) failed(taskID, kind, name string, shared bool, state, msg string) error {
	return l.update(taskID, kind, name, func(r *runnerapi.Resource) {
		if r.State == "" {
			r.State, r.Shared = state, shared
		}
		r.Attempts++
		r.Error = cut(msg)
	})
}

func (l *ledger) update(taskID, kind, name string, f func(*runnerapi.Resource)) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := l.find(taskID, kind, name)
	if i < 0 {
		l.entries = append(l.entries, ledgerEntry{TaskID: taskID, Resource: runnerapi.Resource{Kind: kind, Name: name}})
		i = len(l.entries) - 1
	}
	e := &l.entries[i]
	f(&e.Resource)
	// At only moves forward, so the API never takes a report for older.
	at := l.now().UTC()
	if !at.After(e.Resource.At) {
		at = e.Resource.At.Add(time.Microsecond)
	}
	e.Resource.At, e.Reported = at, false
	return l.save()
}

// unreported returns, per task, its unreported entries oldest first, at
// most MaxResources each.
func (l *ledger) unreported() map[string][]runnerapi.Resource {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string][]runnerapi.Resource{}
	for _, e := range l.entries {
		if !e.Reported {
			out[e.TaskID] = append(out[e.TaskID], e.Resource)
		}
	}
	for id, rs := range out {
		slices.SortStableFunc(rs, func(a, b runnerapi.Resource) int { return a.At.Compare(b.At) })
		out[id] = rs[:min(len(rs), runnerapi.MaxResources)]
	}
	return out
}

// reported marks sent entries that did not change since; drop removes them
// (the API refused them for good).
func (l *ledger) reported(taskID string, sent []runnerapi.Resource, drop bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range sent {
		i := l.find(taskID, r.Kind, r.Name)
		if i < 0 || !l.entries[i].Resource.At.Equal(r.At) {
			continue
		}
		if drop {
			l.entries = slices.Delete(l.entries, i, i+1)
		} else {
			l.entries[i].Reported = true
		}
	}
	return l.save()
}

// prune removes the entries of closed tasks once all are reported and
// deleted.
func (l *ledger) prune(closed func(taskID string) bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	done := map[string]bool{}
	for _, e := range l.entries {
		ok, seen := done[e.TaskID]
		if !seen {
			ok = closed(e.TaskID)
		}
		done[e.TaskID] = ok && e.Reported && e.Resource.State == runnerapi.ResourceDeleted
	}
	n := len(l.entries)
	l.entries = slices.DeleteFunc(l.entries, func(e ledgerEntry) bool { return done[e.TaskID] })
	if len(l.entries) == n {
		return nil
	}
	return l.save()
}

// record writes a ledger step and nudges the flusher. A failed write is
// returned: nothing is made that the ledger could not record first.
func (r *Runner) record(t task, kind, name string, shared bool, state string) error {
	if err := r.ledger.set(t.ID, kind, name, shared, state); err != nil {
		return err
	}
	r.nudgeFlush()
	return nil
}

// recordFailed counts a failed step of a resource; a write error is only
// logged (the step's own error is what the caller reports).
func (r *Runner) recordFailed(t task, ts *taskState, kind, name string, shared bool, state string, stepErr error) {
	if err := r.ledger.failed(t.ID, kind, name, shared, state, ts.redact(stepErr.Error())); err != nil {
		r.log.Warn("record a failed step in the cleanup ledger", "task", t.ID, "error", err)
	}
	r.nudgeFlush()
}

func (r *Runner) nudgeFlush() {
	select {
	case r.flushKick <- struct{}{}:
	default:
	}
}

// flusher sends the ledger to the API until ctx ends: at once after a
// change, again after retryAfter while something is left.
func (r *Runner) flusher(ctx context.Context) {
	defer r.wg.Done()
	for {
		wait := time.Hour
		if !r.flush(ctx) {
			wait = r.retryAfter
		}
		select {
		case <-ctx.Done():
			return
		case <-r.flushKick:
		case <-time.After(wait):
		}
	}
}

// flush sends each task's unreported entries once and prunes; false when
// something is left to retry.
func (r *Runner) flush(ctx context.Context) bool {
	clean := true
	for id, rs := range r.ledger.unreported() {
		err := r.opt.API.Resources(ctx, id, runnerapi.ResourcesReport{Resources: rs})
		var se *StatusError
		switch {
		case err == nil:
			err = r.ledger.reported(id, rs, false)
		case errors.As(err, &se) && se.Permanent():
			r.log.Warn("the API refused cleanup ledger entries; dropping them", "task", id, "status", se.Code, "error", se.Msg)
			err = r.ledger.reported(id, rs, true)
		default:
			if ctx.Err() == nil {
				r.log.Warn("send the cleanup ledger", "task", id, "error", err)
			}
			clean = false
			continue
		}
		if err != nil {
			r.log.Warn("write the cleanup ledger", "error", err)
			clean = false
		}
	}
	r.mu.Lock()
	open := map[string]bool{}
	for id := range r.latest {
		if ts := r.states[id]; ts == nil || ts.shown != runnerapi.StateClosed {
			open[id] = true
		}
	}
	r.mu.Unlock()
	err := r.ledger.prune(func(id string) bool { return !open[id] })
	if err != nil {
		r.log.Warn("prune the cleanup ledger", "error", err)
	}
	return clean
}

// ensure applies a task's Spec, recording its namespace in the ledger
// before the first create.
func (r *Runner) ensure(ctx context.Context, rt runtime.Runtime, t task, ts *taskState, s runtime.Spec) error {
	e, ok := r.ledger.get(t.ID, runnerapi.ResourceNamespace, s.Namespace)
	// A retry of a failed create keeps its attempts.
	if !ok || (e.State != runnerapi.ResourceCreated && e.State != runnerapi.ResourceCreating) {
		if err := r.record(t, runnerapi.ResourceNamespace, s.Namespace, false, runnerapi.ResourceCreating); err != nil {
			return err
		}
	}
	s.Asleep = ts.asleep // milestone 6: every Ensure keeps a sleeping task asleep
	if err := rt.Ensure(ctx, s); err != nil {

		r.recordFailed(t, ts, runnerapi.ResourceNamespace, s.Namespace, false, runnerapi.ResourceCreating, err)
		return err
	}
	if e, _ = r.ledger.get(t.ID, runnerapi.ResourceNamespace, s.Namespace); e.State != runnerapi.ResourceCreated || e.Attempts > 0 {
		return r.record(t, runnerapi.ResourceNamespace, s.Namespace, false, runnerapi.ResourceCreated)
	}
	return nil
}
