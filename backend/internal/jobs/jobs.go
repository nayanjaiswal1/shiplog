// Package jobs is a Postgres job queue. Workers claim due jobs with FOR
// UPDATE SKIP LOCKED, hold a lease they renew while the handler runs, retry
// failures with exponential backoff and mark a job dead after its last
// attempt. Jobs of one kind and key coalesce while queued and never run at
// the same time, so a burst of identical events costs one run. A worker that
// dies loses its lease and the job is claimed again.
//
// ponytail: lives in shiplog because only shiplog uses it; it moves to kit,
// with the table name in config, when MindForge needs one. Workers poll every
// Poll; add LISTEN/NOTIFY if sub-second pickup ever matters.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/db"
)

const (
	lease       = time.Minute
	maxBackoff  = 30 * time.Minute
	baseBackoff = 30 * time.Second
	keepDead    = 30 * 24 * time.Hour
	maxErrorLen = 2000
)

// Job is a claimed job.
type Job struct {
	ID          int64
	Kind        string
	Key         string
	Payload     json.RawMessage
	Attempt     int // 1 on the first run
	MaxAttempts int
}

// Final reports whether a failure of this run makes the job dead.
func (j Job) Final() bool { return j.Attempt >= j.MaxAttempts }

// Handler runs one job. It must be idempotent: a job may run again after a
// worker dies or a lease is lost. Return Permanent to stop retrying and
// RetryAfter to run again later without using up an attempt.
type Handler func(ctx context.Context, j Job) error

type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent marks err as not worth retrying: the job goes dead.
func Permanent(err error) error { return permanentError{err} }

type retryAfterError struct{ d time.Duration }

func (e retryAfterError) Error() string { return fmt.Sprintf("retry after %s", e.d) }

// RetryAfter puts the job back to run after d without counting the attempt.
func RetryAfter(d time.Duration) error { return retryAfterError{d} }

// Execer is a pool or a transaction.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Enqueue adds a job. While a job of the same kind and key is queued the new
// one is dropped: the waiting job does the same work.
func Enqueue(ctx context.Context, q Execer, kind, key string, payload any, maxAttempts int) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("jobs: encode %s payload: %w", kind, err)
	}
	if _, err := q.Exec(ctx,
		`INSERT INTO jobs (kind, key, payload, max_attempts) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (kind, key) WHERE status = 'queued' DO NOTHING`,
		kind, key, raw, maxAttempts); err != nil {
		return fmt.Errorf("jobs: enqueue %s: %w", kind, err)
	}
	return nil
}

// Queue runs registered handlers on up to Workers jobs at a time.
type Queue struct {
	pool     *pgxpool.Pool
	workers  int
	poll     time.Duration
	handlers map[string]Handler
}

// New returns a Queue running at most workers jobs at once in this process.
func New(pool *pgxpool.Pool, workers int) *Queue {
	return &Queue{pool: pool, workers: workers, poll: 2 * time.Second, handlers: map[string]Handler{}}
}

// Handle registers the handler of a kind. Call before Run.
func (q *Queue) Handle(kind string, h Handler) { q.handlers[kind] = h }

// Run claims and runs jobs until ctx ends, then waits for running handlers,
// whose jobs go back to the queue without using up an attempt.
func (q *Queue) Run(ctx context.Context) {
	kinds := make([]string, 0, len(q.handlers))
	for k := range q.handlers {
		kinds = append(kinds, k)
	}
	slots := make(chan struct{}, q.workers)
	var wg sync.WaitGroup
	defer wg.Wait()
	sweep := time.Now()
	for ctx.Err() == nil {
		if time.Since(sweep) > time.Minute {
			sweep = time.Now()
			if err := q.Sweep(ctx); err != nil && ctx.Err() == nil {
				slog.Error("jobs: sweep", "error", err)
			}
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		j, ok, err := q.claim(ctx, kinds)
		if err != nil || !ok {
			<-slots
			if err != nil && ctx.Err() == nil {
				slog.Error("jobs: claim", "error", err)
			}
			sleep(ctx, q.poll)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			q.run(ctx, j)
		}()
	}
}

// claim takes the oldest due job of the given kinds, or one whose worker
// lost its lease, unless a job with the same kind and key is running.
func (q *Queue) claim(ctx context.Context, kinds []string) (Job, bool, error) {
	var j Job
	err := q.pool.QueryRow(ctx,
		`UPDATE jobs SET status = 'running', attempts = attempts + 1, locked_until = now() + $2::interval, updated_at = now()
		 WHERE id = (
		   SELECT c.id FROM jobs c
		   WHERE c.kind = ANY($1)
		     AND ((c.status = 'queued' AND c.run_at <= now())
		       OR (c.status = 'running' AND c.locked_until < now() AND c.attempts < c.max_attempts))
		     AND NOT EXISTS (SELECT 1 FROM jobs r WHERE r.kind = c.kind AND r.key = c.key AND r.id <> c.id
		                     AND r.status = 'running' AND r.locked_until >= now())
		   ORDER BY c.run_at, c.id FOR UPDATE SKIP LOCKED LIMIT 1)
		 RETURNING id, kind, key, payload, attempts, max_attempts`,
		kinds, interval(lease)).Scan(&j.ID, &j.Kind, &j.Key, &j.Payload, &j.Attempt, &j.MaxAttempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, fmt.Errorf("jobs: claim: %w", err)
	}
	return j, true, nil
}

// run calls the handler, renewing the lease meanwhile, and records the outcome.
func (q *Queue) run(ctx context.Context, j Job) {
	hctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go q.renew(hctx, cancel, j)
	err := call(hctx, q.handlers[j.Kind], j)
	cancel()
	fctx, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	if ferr := q.finish(fctx, j, err, ctx.Err() != nil); ferr != nil {
		slog.Error("jobs: record outcome", "job", j.ID, "kind", j.Kind, "error", ferr)
	}
}

// renew extends the lease until ctx ends; a lease taken over by another
// worker cancels the handler.
func (q *Queue) renew(ctx context.Context, cancel context.CancelFunc, j Job) {
	t := time.NewTicker(lease / 3)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		tag, err := q.pool.Exec(ctx,
			`UPDATE jobs SET locked_until = now() + $3::interval WHERE id = $1 AND attempts = $2 AND status = 'running'`,
			j.ID, j.Attempt, interval(lease))
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("jobs: renew lease", "job", j.ID, "error", err)
			}
			continue
		}
		if tag.RowsAffected() == 0 {
			slog.Warn("jobs: lease lost", "job", j.ID, "kind", j.Kind)
			cancel()
			return
		}
	}
}

func call(ctx context.Context, h Handler, j Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return h(ctx, j)
}

// finish deletes a done job, requeues a failed one with backoff, or marks it
// dead. Every write is guarded by the attempt, so a worker that lost its
// lease cannot touch the job's next run.
func (q *Queue) finish(ctx context.Context, j Job, err error, shutdown bool) error {
	if err == nil {
		_, derr := q.pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1 AND attempts = $2`, j.ID, j.Attempt)
		return derr
	}
	var later retryAfterError
	var perm permanentError
	switch {
	case shutdown:
		return q.requeue(ctx, j, 0, true, "")
	case errors.As(err, &later):
		return q.requeue(ctx, j, later.d, true, "")
	case errors.As(err, &perm) || j.Final():
		slog.Error("jobs: dead", "job", j.ID, "kind", j.Kind, "key", j.Key, "attempt", j.Attempt, "error", err)
		_, derr := q.pool.Exec(ctx,
			`UPDATE jobs SET status = 'dead', locked_until = NULL, last_error = $3, updated_at = now()
			 WHERE id = $1 AND attempts = $2`, j.ID, j.Attempt, truncate(err.Error()))
		return derr
	default:
		slog.Warn("jobs: retry", "job", j.ID, "kind", j.Kind, "attempt", j.Attempt, "error", err)
		return q.requeue(ctx, j, backoff(j.Attempt), false, err.Error())
	}
}

// requeue puts the job back. If an identical job was queued meanwhile, that
// one does the work and this one is dropped.
func (q *Queue) requeue(ctx context.Context, j Job, after time.Duration, refund bool, msg string) error {
	back := 0
	if refund {
		back = 1
	}
	_, err := q.pool.Exec(ctx,
		`UPDATE jobs SET status = 'queued', locked_until = NULL, run_at = now() + $3::interval,
		   attempts = attempts - $4, last_error = CASE WHEN $5 = '' THEN last_error ELSE $5 END, updated_at = now()
		 WHERE id = $1 AND attempts = $2`,
		j.ID, j.Attempt, interval(after), back, truncate(msg))
	if db.IsUniqueViolation(err) {
		_, err = q.pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1 AND attempts = $2`, j.ID, j.Attempt)
	}
	return err
}

// Sweep marks dead the jobs whose worker died on their last attempt and
// deletes dead jobs older than 30 days. Run calls it every minute.
func (q *Queue) Sweep(ctx context.Context) error {
	if _, err := q.pool.Exec(ctx,
		`UPDATE jobs SET status = 'dead', locked_until = NULL, last_error = 'The worker stopped on the last attempt.', updated_at = now()
		 WHERE status = 'running' AND locked_until < now() AND attempts >= max_attempts`); err != nil {
		return fmt.Errorf("jobs: mark abandoned: %w", err)
	}
	if _, err := q.pool.Exec(ctx,
		`DELETE FROM jobs WHERE status = 'dead' AND updated_at < now() - $1::interval`, interval(keepDead)); err != nil {
		return fmt.Errorf("jobs: prune dead: %w", err)
	}
	return nil
}

// backoff is the wait before attempt n+1: 30s doubling to 30m, ±20%.
func backoff(n int) time.Duration {
	d := baseBackoff << min(max(n-1, 0), 10)
	d = min(d, maxBackoff)
	return d + time.Duration((rand.Float64()*0.4-0.2)*float64(d))
}

func interval(d time.Duration) string { return fmt.Sprintf("%d milliseconds", d.Milliseconds()) }

func truncate(s string) string {
	if len(s) > maxErrorLen {
		return strings.ToValidUTF8(s[:maxErrorLen], "")
	}
	return s
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}
