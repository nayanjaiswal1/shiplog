package tasks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// The cleanup ledger and growth of UI-only tasks (contracts m3 §4.3, §4.4).

const (
	maxResourceError = 2000
	maxGrowPath      = 1000
	// resourceClock is how far ahead of the API's clock an entry may be.
	resourceClock = 5 * time.Minute
	// maxTaskResources bounds the ledger rows a task's detail shows.
	//
	// ponytail: a task has a namespace and at most a few shared databases,
	// buckets and logins; a runner reporting thousands of names is cut here.
	// Page the ledger if a task ever needs more.
	maxTaskResources = 200
)

// validateResources checks a ledger report (400) and cleans its errors.
func validateResources(rep *runnerapi.ResourcesReport, now time.Time) error {
	if len(rep.Resources) == 0 || len(rep.Resources) > runnerapi.MaxResources {
		return badReport("send 1 to %d resources", runnerapi.MaxResources)
	}
	for i := range rep.Resources {
		r := &rep.Resources[i]
		if !validResourceKind(r.Kind) {
			return badReport("resource kind %q is not known", r.Kind)
		}
		switch r.State {
		case runnerapi.ResourceCreating, runnerapi.ResourceCreated, runnerapi.ResourceDeleting, runnerapi.ResourceDeleted:
		default:
			return badReport("resource state %q is not known", r.State)
		}
		if !validResourceName(r.Name) {
			return badReport("a resource name must be 1 to %d characters of valid UTF-8", maxResourceName)
		}
		if r.Attempts < 0 {
			return badReport("attempts must not be negative")
		}
		if r.At.IsZero() || r.At.After(now.Add(resourceClock)) {
			return badReport("at must be set and at most %s ahead of the API's clock", resourceClock)
		}
		r.Error = cutBytes(strings.ReplaceAll(strings.ToValidUTF8(r.Error, "?"), "\x00", ""), maxResourceError)
	}
	return nil
}

// ReportResources stores ledger entries of the caller's task, closed or not
// (a flush may arrive after closed). An entry older than the stored one is
// ignored.
func (s *Service) ReportResources(ctx context.Context, c caller, taskID string, rep runnerapi.ResourcesReport) error {
	if err := validateResources(&rep, time.Now()); err != nil {
		return err
	}
	var found bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE id = $1 AND runner_id = $2)`, taskID, c.ID).Scan(&found); err != nil {
		return fmt.Errorf("tasks: load for resources: %w", err)
	}
	if !found {
		return ErrNotFound
	}
	// One row per key, the newest entry (the later one on a tie): an upsert
	// cannot touch a row twice in one statement.
	latest := map[[2]string]runnerapi.Resource{}
	var order [][2]string
	for _, r := range rep.Resources {
		k := [2]string{r.Kind, r.Name}
		old, seen := latest[k]
		if !seen {
			order = append(order, k)
		}
		if !seen || !r.At.Before(old.At) {
			latest[k] = r
		}
	}
	n := len(order)
	kinds, names, states, errs := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	shared, attempts, at := make([]bool, n), make([]int32, n), make([]time.Time, n)
	for i, k := range order {
		r := latest[k]
		kinds[i], names[i], states[i], errs[i] = r.Kind, r.Name, r.State, r.Error
		shared[i], attempts[i], at[i] = r.Shared, int32(min(r.Attempts, 1<<30)), r.At
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO task_resources (task_id, kind, name, state, shared, attempts, last_error, updated_at)
		 SELECT $1, k, n, st, sh, a, e, at
		 FROM unnest($2::text[], $3::text[], $4::text[], $5::bool[], $6::int[], $7::text[], $8::timestamptz[]) AS x(k, n, st, sh, a, e, at)
		 ON CONFLICT (task_id, kind, name) DO UPDATE SET
		   state = EXCLUDED.state, shared = EXCLUDED.shared, attempts = EXCLUDED.attempts,
		   last_error = EXCLUDED.last_error, updated_at = EXCLUDED.updated_at
		 WHERE task_resources.updated_at <= EXCLUDED.updated_at`,
		taskID, kinds, names, states, shared, attempts, errs, at); err != nil {
		return fmt.Errorf("tasks: save resources: %w", err)
	}
	return nil
}

// resources returns a task's ledger, kind then name.
func (s *Service) resources(ctx context.Context, taskID string) ([]TaskResource, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT kind, name, state, shared, attempts, last_error, updated_at FROM task_resources
		 WHERE task_id = $1 ORDER BY kind, name LIMIT $2`, taskID, maxTaskResources)
	if err != nil {
		return nil, fmt.Errorf("tasks: resources: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (TaskResource, error) {
		var x TaskResource
		err := r.Scan(&x.Kind, &x.Name, &x.State, &x.Shared, &x.Attempts, &x.Error, &x.UpdatedAt)
		x.Stuck = x.Attempts >= runnerapi.FailedAttempts
		return x, err
	})
	if err != nil {
		return nil, fmt.Errorf("tasks: scan resources: %w", err)
	}
	if out == nil {
		out = []TaskResource{}
	}
	return out, nil
}

// Grow makes the caller's UI-only task full stack because its agent changed
// path outside types.ui, and releases its shared backend. A task already
// full stack is left as it is.
func (s *Service) Grow(ctx context.Context, c caller, taskID string, req runnerapi.GrowRequest) error {
	if req.Path == "" || !utf8.ValidString(req.Path) || strings.ContainsRune(req.Path, 0) || utf8.RuneCountInString(req.Path) > maxGrowPath {
		return badReport("path must be 1 to %d characters of text", maxGrowPath)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin grow: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	var typ string
	var backendID *string
	err = tx.QueryRow(ctx,
		`SELECT type, backend_task_id::text FROM tasks WHERE id = $1 AND runner_id = $2 AND state <> 'closed' FOR UPDATE`,
		taskID, c.ID).Scan(&typ, &backendID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load for grow: %w", err)
	}
	if typ != runnerapi.TypeUI {
		return nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET settings = jsonb_set(settings, '{type}', to_jsonb($2::text)),
		        sources = jsonb_set(sources, '{type}', to_jsonb($3::text)),
		        backend_task_id = NULL, generation = nextval('task_generation_seq'), updated_at = now()
		 WHERE id = $1`, taskID, runnerapi.TypeFull, plan.SourceAgent); err != nil {
		return fmt.Errorf("tasks: grow: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO task_events (task_id, level, message) VALUES ($1, 'info', $2)`,
		taskID, cutBytes("Became full stack: the agent changed "+req.Path, maxMessage)); err != nil {
		return fmt.Errorf("tasks: grow event: %w", err)
	}
	if backendID != nil {
		if err := releaseBackend(ctx, tx, *backendID); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit grow: %w", err)
	}
	return nil
}

func (s *Service) handleRunnerResources(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var rep runnerapi.ResourcesReport
	if !decodeStrict(w, r, &rep) {
		return
	}
	if err := s.ReportResources(r.Context(), runnerFrom(r.Context()), id, rep); err != nil {
		writeRunnerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRunnerGrow(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req runnerapi.GrowRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	if err := s.Grow(r.Context(), runnerFrom(r.Context()), id, req); err != nil {
		writeRunnerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
