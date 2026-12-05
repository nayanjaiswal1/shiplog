package jobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
)

func TestQueue(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t, migrations.FS)
	q := New(pool, 1)
	kinds := []string{"k"}
	boom := errors.New("boom")

	state := func(id int64) (status string, attempts int, due bool) {
		t.Helper()
		err := pool.QueryRow(ctx, `SELECT status, attempts, run_at <= now() FROM jobs WHERE id = $1`, id).Scan(&status, &attempts, &due)
		if err != nil {
			return "gone", 0, false
		}
		return status, attempts, due
	}
	claim := func(want bool) Job {
		t.Helper()
		j, ok, err := q.claim(ctx, kinds)
		if err != nil || ok != want {
			t.Fatalf("claim = %+v, %v, %v; want ok=%v", j, ok, err, want)
		}
		return j
	}
	enqueue := func(key string) {
		t.Helper()
		if err := Enqueue(ctx, pool, "k", key, map[string]string{"key": key}, 2); err != nil {
			t.Fatal(err)
		}
	}
	makeDue := func() { dbtest.Exec(t, pool, `UPDATE jobs SET run_at = now() WHERE status = 'queued'`) }

	// Identical jobs coalesce while queued.
	enqueue("a")
	enqueue("a")
	if n := count(t, pool, `status = 'queued'`); n != 1 {
		t.Fatalf("queued = %d", n)
	}

	// A running key blocks its twin; a failure while the twin waits drops
	// the failed job, since the twin does the same work.
	j := claim(true)
	if j.Attempt != 1 || j.Final() || string(j.Payload) != `{"key": "a"}` {
		t.Fatalf("claimed %+v", j)
	}
	enqueue("a")
	claim(false)
	if err := q.finish(ctx, j, boom, false); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := state(j.ID); s != "gone" || count(t, pool, `true`) != 1 {
		t.Fatalf("failed job with a waiting twin: %s", s)
	}

	// A failure is retried after a backoff; the last attempt's failure is dead.
	j = claim(true)
	if err := q.finish(ctx, j, boom, false); err != nil {
		t.Fatal(err)
	}
	if s, n, due := state(j.ID); s != "queued" || n != 1 || due {
		t.Fatalf("after a failure: %s attempts=%d due=%v", s, n, due)
	}
	claim(false)
	makeDue()
	j = claim(true)
	if !j.Final() {
		t.Fatalf("attempt %d of %d is not final", j.Attempt, j.MaxAttempts)
	}
	if err := q.finish(ctx, j, boom, false); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := state(j.ID); s != "dead" {
		t.Fatalf("after the last attempt: %s", s)
	}

	// Permanent errors die at once; RetryAfter and shutdown give the attempt back.
	enqueue("b")
	j = claim(true)
	if err := q.finish(ctx, j, Permanent(boom), false); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := state(j.ID); s != "dead" {
		t.Fatalf("permanent: %s", s)
	}
	enqueue("c")
	j = claim(true)
	if err := q.finish(ctx, j, RetryAfter(time.Minute), false); err != nil {
		t.Fatal(err)
	}
	if s, n, due := state(j.ID); s != "queued" || n != 0 || due {
		t.Fatalf("retry after: %s attempts=%d due=%v", s, n, due)
	}
	makeDue()
	j = claim(true)
	if err := q.finish(ctx, j, context.Canceled, true); err != nil {
		t.Fatal(err)
	}
	if s, n, due := state(j.ID); s != "queued" || n != 0 || !due {
		t.Fatalf("shutdown: %s attempts=%d due=%v", s, n, due)
	}

	// A worker that lost its lease is replaced; its late outcome is ignored.
	stale := claim(true)
	dbtest.Exec(t, pool, `UPDATE jobs SET locked_until = now() - interval '1 second' WHERE id = $1`, stale.ID)
	j = claim(true)
	if j.ID != stale.ID || j.Attempt != 2 {
		t.Fatalf("reclaimed %+v", j)
	}
	if err := q.finish(ctx, stale, nil, false); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := state(j.ID); s != "running" {
		t.Fatalf("stale worker touched the job: %s", s)
	}

	// A job whose worker died on its last attempt is swept dead; done jobs go.
	dbtest.Exec(t, pool, `UPDATE jobs SET locked_until = now() - interval '1 second' WHERE id = $1`, j.ID)
	claim(false)
	if err := q.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := state(j.ID); s != "dead" {
		t.Fatalf("abandoned: %s", s)
	}
	enqueue("d")
	j = claim(true)
	if err := q.finish(ctx, j, nil, false); err != nil {
		t.Fatal(err)
	}
	if s, _, _ := state(j.ID); s != "gone" {
		t.Fatalf("done job: %s", s)
	}
}

func TestBackoff(t *testing.T) {
	if d := backoff(1); d < 24*time.Second || d > 36*time.Second {
		t.Errorf("backoff(1) = %s", d)
	}
	if d := backoff(40); d < 24*time.Minute || d > 36*time.Minute {
		t.Errorf("backoff(40) = %s", d)
	}
}

func count(t *testing.T, pool *pgxpool.Pool, where string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE `+where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
