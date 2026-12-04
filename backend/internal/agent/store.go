package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrNotFound means no such test or run for this owner.
	ErrNotFound = errors.New("agent: not found")
	// ErrQueueFull means the owner has too many runs waiting.
	ErrQueueFull = errors.New("agent: too many runs queued")
)

const (
	testPage         = 50
	maxQueuedPerUser = 20
	claimFor         = 3 * time.Minute // a run not finished by then is re-queued
)

// Store keeps saved tests and their runs. Every query is owner-scoped.
type Store struct{ pool *pgxpool.Pool }

// NewStore returns a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// TestSummary is a saved test in a list, with its latest run.
type TestSummary struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	StartURL   string     `json:"start_url"`
	Steps      int        `json:"steps"`
	CreatedAt  time.Time  `json:"created_at"`
	LastStatus string     `json:"last_status,omitempty"`
	LastRunAt  *time.Time `json:"last_run_at,omitempty"`
}

// Test is a saved test.
type Test struct {
	ID        string    `json:"id"`
	Spec      Spec      `json:"spec"`
	CreatedAt time.Time `json:"created_at"`
}

// Run is one replay of a test.
type Run struct {
	ID         int64      `json:"id"`
	TestID     string     `json:"test_id"`
	Status     string     `json:"status"`
	Result     RunResult  `json:"result"`
	Error      string     `json:"error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Create saves a test.
func (s *Store) Create(ctx context.Context, ownerID string, spec Spec) (string, error) {
	if err := spec.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	var id string
	err = s.pool.QueryRow(ctx, `INSERT INTO ui_tests (owner_id, name, spec) VALUES ($1, $2, $3) RETURNING id`,
		ownerID, spec.Name, raw).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("agent: create test: %w", err)
	}
	return id, nil
}

// List returns the owner's newest tests, before the cursor (a test id) if set.
func (s *Store) List(ctx context.Context, ownerID, before string) ([]TestSummary, string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT t.id, t.name, COALESCE(t.spec->>'start_url', ''), jsonb_array_length(t.spec->'steps'), t.created_at,
		        r.status, r.created_at
		 FROM ui_tests t
		 LEFT JOIN LATERAL (SELECT status, created_at FROM ui_test_runs WHERE test_id = t.id ORDER BY id DESC LIMIT 1) r ON true
		 WHERE t.owner_id = $1
		   AND ($2 = '' OR (t.created_at, t.id) < (SELECT created_at, id FROM ui_tests WHERE id = NULLIF($2, '')::uuid AND owner_id = $1))
		 ORDER BY t.created_at DESC, t.id DESC LIMIT $3`, ownerID, before, testPage+1)
	if err != nil {
		return nil, "", fmt.Errorf("agent: list tests: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TestSummary, error) {
		var t TestSummary
		var status *string
		err := r.Scan(&t.ID, &t.Name, &t.StartURL, &t.Steps, &t.CreatedAt, &status, &t.LastRunAt)
		if status != nil {
			t.LastStatus = *status
		}
		return t, err
	})
	if err != nil {
		return nil, "", fmt.Errorf("agent: scan tests: %w", err)
	}
	next := ""
	if len(items) > testPage {
		items = items[:testPage]
		next = items[testPage-1].ID
	}
	return items, next, nil
}

// Get loads one test.
func (s *Store) Get(ctx context.Context, ownerID, id string) (Test, error) {
	var t Test
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, spec, created_at FROM ui_tests WHERE id = $1 AND owner_id = $2`, id, ownerID).
		Scan(&t.ID, &raw, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, fmt.Errorf("agent: get test: %w", err)
	}
	return t, json.Unmarshal(raw, &t.Spec)
}

// Delete removes a test and its runs.
func (s *Store) Delete(ctx context.Context, ownerID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM ui_tests WHERE id = $1 AND owner_id = $2`, id, ownerID)
	if err != nil {
		return fmt.Errorf("agent: delete test: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Enqueue queues a replay of the owner's test.
func (s *Store) Enqueue(ctx context.Context, ownerID, testID string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO ui_test_runs (test_id, owner_id, status)
		 SELECT t.id, t.owner_id, 'queued' FROM ui_tests t
		 WHERE t.id = $1 AND t.owner_id = $2
		   AND (SELECT count(*) FROM ui_test_runs WHERE owner_id = $2 AND status IN ('queued', 'running')) < $3
		 RETURNING id`, testID, ownerID, maxQueuedPerUser).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, gerr := s.Get(ctx, ownerID, testID); gerr != nil {
			return 0, gerr
		}
		return 0, ErrQueueFull
	}
	if err != nil {
		return 0, fmt.Errorf("agent: enqueue: %w", err)
	}
	return id, nil
}

// Runs returns the newest runs of a test.
func (s *Store) Runs(ctx context.Context, ownerID, testID string) ([]Run, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, test_id, status, result, error, created_at, finished_at FROM ui_test_runs
		 WHERE test_id = $1 AND owner_id = $2 ORDER BY id DESC LIMIT 20`, testID, ownerID)
	if err != nil {
		return nil, fmt.Errorf("agent: runs: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Run, error) {
		var run Run
		var raw []byte
		if err := r.Scan(&run.ID, &run.TestID, &run.Status, &raw, &run.Error, &run.CreatedAt, &run.FinishedAt); err != nil {
			return run, err
		}
		_ = json.Unmarshal(raw, &run.Result)
		return run, nil
	})
}

// claim takes the oldest queued run, or one whose worker died, and its spec.
func (s *Store) claim(ctx context.Context) (int64, Spec, bool, error) {
	var id int64
	var raw []byte
	err := s.pool.QueryRow(ctx,
		`UPDATE ui_test_runs r SET status = 'running', started_at = now(), claimed_until = now() + $1::interval
		 FROM ui_tests t
		 WHERE r.id = (SELECT id FROM ui_test_runs
		               WHERE status = 'queued' OR (status = 'running' AND claimed_until < now())
		               ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1)
		   AND t.id = r.test_id
		 RETURNING r.id, t.spec`, fmt.Sprintf("%d seconds", int(claimFor.Seconds()))).Scan(&id, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, Spec{}, false, nil
	}
	if err != nil {
		return 0, Spec{}, false, fmt.Errorf("agent: claim: %w", err)
	}
	var spec Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return id, spec, true, s.finish(ctx, id, RunResult{}, fmt.Errorf("stored test is invalid: %w", err))
	}
	return id, spec, true, nil
}

func (s *Store) finish(ctx context.Context, id int64, res RunResult, runErr error) error {
	status, msg := "failed", ""
	switch {
	case runErr != nil:
		status, msg = "error", runErr.Error()
	case res.Passed:
		status = "passed"
	}
	raw, _ := json.Marshal(res)
	_, err := s.pool.Exec(ctx,
		`UPDATE ui_test_runs SET status = $2, result = $3, error = $4, finished_at = now(), claimed_until = NULL WHERE id = $1`,
		id, status, raw, msg)
	if err != nil {
		return fmt.Errorf("agent: finish run: %w", err)
	}
	return nil
}
