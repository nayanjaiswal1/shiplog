package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/nayanjaiswal1/kit/db/dbtest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/store/migrations"
)

func TestStoreAndQueue(t *testing.T) {
	pool := dbtest.New(t, migrations.FS)
	ctx := context.Background()
	var alice, bob string
	for i, id := range []*string{&alice, &bob} {
		if err := pool.QueryRow(ctx, `INSERT INTO users (github_id, login, github_token_enc) VALUES ($1, $2, '\x00') RETURNING id`, 100+i, fmt.Sprint("u", i)).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	st := NewStore(pool)
	spec := Spec{Name: "search shoes", StartURL: "https://shop.example/", Steps: []Step{
		{Action: "navigate", URL: "https://shop.example/"}, {Action: "expect_text", Text: "shoes"},
	}}
	id, err := st.Create(ctx, alice, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Create(ctx, alice, Spec{Name: "bad", Steps: []Step{{Action: "eval"}}}); err == nil {
		t.Fatal("invalid spec saved")
	}

	// Owner scoping: bob sees nothing of alice's.
	if _, err := st.Get(ctx, bob, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob Get: %v", err)
	}
	if _, err := st.Enqueue(ctx, bob, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob Enqueue: %v", err)
	}
	if err := st.Delete(ctx, bob, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob Delete: %v", err)
	}
	if items, _, err := st.List(ctx, bob, ""); err != nil || len(items) != 0 {
		t.Errorf("bob List: %v %v", items, err)
	}

	// Pagination.
	for i := range testPage + 2 {
		if _, err := st.Create(ctx, alice, Spec{Name: fmt.Sprint("t", i), Steps: spec.Steps}); err != nil {
			t.Fatal(err)
		}
	}
	page1, next, err := st.List(ctx, alice, "")
	if err != nil || len(page1) != testPage || next == "" {
		t.Fatalf("page 1: %d items, next %q, %v", len(page1), next, err)
	}
	page2, next2, err := st.List(ctx, alice, next)
	if err != nil || len(page2) != 3 || next2 != "" {
		t.Fatalf("page 2: %d items, next %q, %v", len(page2), next2, err)
	}

	// Queue: two workers never claim the same run.
	r1, err := st.Enqueue(ctx, alice, id)
	if err != nil {
		t.Fatal(err)
	}
	r2, _ := st.Enqueue(ctx, alice, id)
	a, sa, okA, errA := st.claim(ctx)
	b, _, okB, errB := st.claim(ctx)
	if errA != nil || errB != nil || !okA || !okB || a == b {
		t.Fatalf("claims: %d %d %v %v", a, b, errA, errB)
	}
	if sa.Name != "search shoes" {
		t.Errorf("claimed spec %+v", sa)
	}
	if _, _, ok, _ := st.claim(ctx); ok {
		t.Error("claimed from an empty queue")
	}
	if err := st.finish(ctx, r1, RunResult{Passed: true}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.finish(ctx, r2, RunResult{Passed: false, Steps: []StepResult{{Index: 1, Error: "missing"}}}, nil); err != nil {
		t.Fatal(err)
	}
	runs, err := st.Runs(ctx, alice, id)
	if err != nil || len(runs) != 2 || runs[0].Status != "failed" || runs[1].Status != "passed" || runs[0].Result.Steps[0].Error != "missing" {
		t.Fatalf("runs: %+v %v", runs, err)
	}

	// A crashed worker's run is re-queued once its claim expires.
	r3, _ := st.Enqueue(ctx, alice, id)
	if _, _, ok, _ := st.claim(ctx); !ok {
		t.Fatal("no claim")
	}
	dbtest.Exec(t, pool, `UPDATE ui_test_runs SET claimed_until = now() - interval '1 second' WHERE id = $1`, r3)
	if got, _, ok, _ := st.claim(ctx); !ok || got != r3 {
		t.Errorf("expired claim not re-queued: %d %v", got, ok)
	}

	// Per-user queue cap.
	for i := 0; ; i++ {
		if _, err := st.Enqueue(ctx, alice, id); errors.Is(err, ErrQueueFull) {
			break
		} else if err != nil || i > maxQueuedPerUser {
			t.Fatalf("queue cap not enforced: %v", err)
		}
	}

	if err := st.Delete(ctx, alice, id); err != nil {
		t.Fatal(err)
	}
	var left int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ui_test_runs WHERE test_id = $1`, id).Scan(&left)
	if left != 0 {
		t.Errorf("runs left after delete: %d", left)
	}
}
