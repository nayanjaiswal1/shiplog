// Package qa is shiplog's AI testing: Claude reads a project's site, repos
// and notes, writes test cases, and runs them in a real headless Chrome.
// Every query is scoped to a project the caller has already been authorised for.
package qa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound means no such case, run or result in this project.
var ErrNotFound = errors.New("qa: not found")

// MaxCases bounds a project's test cases, so the case list needs no paging.
const MaxCases = 500

// RunPageSize bounds the run list.
const RunPageSize = 30

// Settings is what the agent needs to test a project's site.
type Settings struct {
	TargetURL     string    `json:"target_url"`
	Notes         string    `json:"notes"`
	LoginUsername string    `json:"login_username"`
	HasPassword   bool      `json:"has_password"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Case is a test case. Status is its newest result ("" when never run).
type Case struct {
	ID         string     `json:"id"`
	Code       string     `json:"code"`
	Feature    string     `json:"feature"`
	Title      string     `json:"title"`
	Priority   string     `json:"priority"`
	Steps      []string   `json:"steps"`
	Expected   string     `json:"expected"`
	NeedsLogin bool       `json:"needs_login"`
	Status     string     `json:"status"`
	Summary    string     `json:"summary"`
	LastRunAt  *time.Time `json:"last_run_at"`
}

// Run is one generate or run job.
type Run struct {
	ID           int64      `json:"id"`
	Kind         string     `json:"kind"`
	Status       string     `json:"status"`
	Error        string     `json:"error"`
	Total        int        `json:"total"`
	Done         int        `json:"done"`
	Passed       int        `json:"passed"`
	Failed       int        `json:"failed"`
	Blocked      int        `json:"blocked"`
	InputTokens  int64      `json:"input_tokens"`
	OutputTokens int64      `json:"output_tokens"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
}

// Result is one case's outcome in one run.
type Result struct {
	ID            int64     `json:"id"`
	RunID         int64     `json:"run_id"`
	CaseID        string    `json:"case_id"`
	CaseCode      string    `json:"case_code"`
	CaseTitle     string    `json:"case_title"`
	Status        string    `json:"status"`
	Summary       string    `json:"summary"`
	Steps         []Step    `json:"steps"`
	HasScreenshot bool      `json:"has_screenshot"`
	DurationMS    int       `json:"duration_ms"`
	CreatedAt     time.Time `json:"created_at"`
}

type store struct{ pool *pgxpool.Pool }

func (s store) settings(ctx context.Context, projectID string) (Settings, []byte, error) {
	var st Settings
	var pw []byte
	err := s.pool.QueryRow(ctx,
		`SELECT target_url, notes, login_username, login_password_enc, updated_at FROM qa_settings WHERE project_id = $1`, projectID,
	).Scan(&st.TargetURL, &st.Notes, &st.LoginUsername, &pw, &st.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, nil, ErrNotFound
	}
	if err != nil {
		return Settings{}, nil, fmt.Errorf("qa: settings: %w", err)
	}
	st.HasPassword = pw != nil
	return st, pw, nil
}

// saveSettings upserts; password nil keeps the stored one, clearPassword drops it.
func (s store) saveSettings(ctx context.Context, projectID string, st Settings, password []byte, clearPassword bool) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO qa_settings (project_id, target_url, notes, login_username, login_password_enc) VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (project_id) DO UPDATE SET target_url = EXCLUDED.target_url, notes = EXCLUDED.notes,
		   login_username = EXCLUDED.login_username, updated_at = now(),
		   login_password_enc = CASE WHEN $6 THEN NULL ELSE COALESCE(EXCLUDED.login_password_enc, qa_settings.login_password_enc) END`,
		projectID, st.TargetURL, st.Notes, st.LoginUsername, password, clearPassword)
	if err != nil {
		return fmt.Errorf("qa: save settings: %w", err)
	}
	return nil
}

const caseColumns = `c.id::text, c.code, c.feature, c.title, c.priority, c.steps, c.expected, c.needs_login,
	COALESCE(r.status, ''), COALESCE(r.summary, ''), r.created_at`

// latestResult joins each case to its newest result.
const latestResult = `LEFT JOIN LATERAL (SELECT status, summary, created_at FROM qa_results
	WHERE case_id = c.id ORDER BY id DESC LIMIT 1) r ON true`

func scanCase(row pgx.Row) (Case, error) {
	var c Case
	var steps []byte
	if err := row.Scan(&c.ID, &c.Code, &c.Feature, &c.Title, &c.Priority, &steps, &c.Expected, &c.NeedsLogin, &c.Status, &c.Summary, &c.LastRunAt); err != nil {
		return c, err
	}
	if err := json.Unmarshal(steps, &c.Steps); err != nil {
		return c, fmt.Errorf("decode steps: %w", err)
	}
	if c.Steps == nil {
		c.Steps = []string{}
	}
	return c, nil
}

func (s store) cases(ctx context.Context, projectID string) ([]Case, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+caseColumns+` FROM qa_cases c `+latestResult+` WHERE c.project_id = $1 ORDER BY c.feature, c.code LIMIT $2`,
		projectID, MaxCases)
	if err != nil {
		return nil, fmt.Errorf("qa: cases: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Case, error) { return scanCase(r) })
	if err != nil {
		return nil, fmt.Errorf("qa: scan cases: %w", err)
	}
	if out == nil {
		out = []Case{}
	}
	return out, nil
}

func (s store) caseByID(ctx context.Context, projectID, id string) (Case, error) {
	c, err := scanCase(s.pool.QueryRow(ctx,
		`SELECT `+caseColumns+` FROM qa_cases c `+latestResult+` WHERE c.project_id = $1 AND c.id = $2`, projectID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Case{}, ErrNotFound
	}
	if err != nil {
		return Case{}, fmt.Errorf("qa: case: %w", err)
	}
	return c, nil
}

func (s store) deleteCase(ctx context.Context, projectID, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM qa_cases WHERE project_id = $1 AND id = $2`, projectID, id)
	if err != nil {
		return false, fmt.Errorf("qa: delete case: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

var nonLetters = regexp.MustCompile(`[^A-Z]`)

// codePrefix turns a feature name into a case-code prefix: "Sign in" -> "SIG".
func codePrefix(feature string) string {
	p := nonLetters.ReplaceAllString(strings.ToUpper(feature), "")
	if len(p) > 3 {
		p = p[:3]
	}
	if p == "" {
		p = "GEN"
	}
	return p
}

// addCases inserts new cases, numbering codes per prefix after the highest
// existing one, skipping titles the project already has and stopping at
// MaxCases. It returns how many were added.
func (s store) addCases(ctx context.Context, projectID string, cases []Case) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("qa: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// Serialises concurrent generators of one project (one job per project already makes this rare).
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "qa_cases:"+projectID); err != nil {
		return 0, fmt.Errorf("qa: lock: %w", err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM qa_cases WHERE project_id = $1`, projectID).Scan(&count); err != nil {
		return 0, fmt.Errorf("qa: count cases: %w", err)
	}
	added := 0
	for _, c := range cases {
		if count >= MaxCases {
			break
		}
		prefix := codePrefix(c.Feature)
		steps, err := json.Marshal(c.Steps)
		if err != nil {
			return 0, fmt.Errorf("qa: encode steps: %w", err)
		}
		tag, err := tx.Exec(ctx,
			`INSERT INTO qa_cases (project_id, code, feature, title, priority, steps, expected, needs_login)
			 SELECT $1, $2 || '-' || lpad((COALESCE(max(substring(code FROM '-([0-9]+)$')::int), 0) + 1)::text, 3, '0'), $3, $4, $5, $6, $7, $8
			 FROM qa_cases WHERE project_id = $1 AND code LIKE $2 || '-%'
			 HAVING NOT EXISTS (SELECT 1 FROM qa_cases WHERE project_id = $1 AND lower(title) = lower($4))`,
			projectID, prefix, c.Feature, c.Title, c.Priority, steps, c.Expected, c.NeedsLogin)
		if err != nil {
			return 0, fmt.Errorf("qa: add case: %w", err)
		}
		if tag.RowsAffected() == 1 {
			added++
			count++
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("qa: commit cases: %w", err)
	}
	return added, nil
}

const runColumns = `id, kind, status, error, total, done, passed, failed, blocked, input_tokens, output_tokens, started_at, finished_at`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Kind, &r.Status, &r.Error, &r.Total, &r.Done, &r.Passed, &r.Failed, &r.Blocked,
		&r.InputTokens, &r.OutputTokens, &r.StartedAt, &r.FinishedAt)
	return r, err
}

// runs lists a project's jobs newest first; before is a keyset cursor (0 = first page).
func (s store) runs(ctx context.Context, projectID string, before int64) ([]Run, int64, error) {
	if before <= 0 {
		before = 1<<63 - 1
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+runColumns+` FROM qa_runs WHERE project_id = $1 AND id < $2 ORDER BY id DESC LIMIT $3`,
		projectID, before, RunPageSize+1)
	if err != nil {
		return nil, 0, fmt.Errorf("qa: runs: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Run, error) { return scanRun(r) })
	if err != nil {
		return nil, 0, fmt.Errorf("qa: scan runs: %w", err)
	}
	var next int64
	if len(out) > RunPageSize {
		out = out[:RunPageSize]
		next = out[RunPageSize-1].ID
	}
	if out == nil {
		out = []Run{}
	}
	return out, next, nil
}

func (s store) run(ctx context.Context, projectID string, id int64) (Run, error) {
	r, err := scanRun(s.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM qa_runs WHERE project_id = $1 AND id = $2`, projectID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("qa: run: %w", err)
	}
	return r, nil
}

// activeRun is the project's running job, or nil.
func (s store) activeRun(ctx context.Context, projectID string) (*Run, error) {
	r, err := scanRun(s.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM qa_runs WHERE project_id = $1 AND status = 'running'`, projectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("qa: active run: %w", err)
	}
	return &r, nil
}

const resultColumns = `x.id, x.run_id, x.case_id::text, c.code, c.title, x.status, x.summary, x.steps, x.screenshot IS NOT NULL, x.duration_ms, x.created_at`

func collectResults(rows pgx.Rows) ([]Result, error) {
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Result, error) {
		var r Result
		var steps []byte
		if err := row.Scan(&r.ID, &r.RunID, &r.CaseID, &r.CaseCode, &r.CaseTitle, &r.Status, &r.Summary, &steps, &r.HasScreenshot, &r.DurationMS, &r.CreatedAt); err != nil {
			return r, err
		}
		if err := json.Unmarshal(steps, &r.Steps); err != nil {
			return r, fmt.Errorf("decode steps: %w", err)
		}
		if r.Steps == nil {
			r.Steps = []Step{}
		}
		return r, nil
	})
	if err != nil {
		return nil, fmt.Errorf("qa: scan results: %w", err)
	}
	if out == nil {
		out = []Result{}
	}
	return out, nil
}

// runResults lists a run's results; a run holds at most MaxCases.
func (s store) runResults(ctx context.Context, runID int64) ([]Result, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+resultColumns+` FROM qa_results x JOIN qa_cases c ON c.id = x.case_id WHERE x.run_id = $1 ORDER BY x.id LIMIT $2`,
		runID, MaxCases)
	if err != nil {
		return nil, fmt.Errorf("qa: run results: %w", err)
	}
	return collectResults(rows)
}

// caseHistory is a case's newest results.
func (s store) caseHistory(ctx context.Context, caseID string) ([]Result, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+resultColumns+` FROM qa_results x JOIN qa_cases c ON c.id = x.case_id WHERE x.case_id = $1 ORDER BY x.id DESC LIMIT 20`, caseID)
	if err != nil {
		return nil, fmt.Errorf("qa: case history: %w", err)
	}
	return collectResults(rows)
}

func (s store) screenshot(ctx context.Context, projectID string, resultID int64) ([]byte, error) {
	var img []byte
	err := s.pool.QueryRow(ctx,
		`SELECT x.screenshot FROM qa_results x JOIN qa_runs r ON r.id = x.run_id WHERE r.project_id = $1 AND x.id = $2`,
		projectID, resultID).Scan(&img)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && img == nil) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("qa: screenshot: %w", err)
	}
	return img, nil
}

// keepScreenshots is how many of a case's newest results keep their image.
const keepScreenshots = 5

func (s store) addResult(ctx context.Context, runID int64, caseID, status, summary string, steps []Step, shot []byte, d time.Duration) error {
	stepsJSON, err := json.Marshal(steps)
	if err != nil {
		return fmt.Errorf("qa: encode steps: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("qa: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if _, err := tx.Exec(ctx,
		`INSERT INTO qa_results (run_id, case_id, status, summary, steps, screenshot, duration_ms) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		runID, caseID, status, summary, stepsJSON, shot, int(d.Milliseconds())); err != nil {
		return fmt.Errorf("qa: add result: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE qa_results SET screenshot = NULL WHERE case_id = $1 AND screenshot IS NOT NULL
		 AND id NOT IN (SELECT id FROM qa_results WHERE case_id = $1 ORDER BY id DESC LIMIT $2)`, caseID, keepScreenshots); err != nil {
		return fmt.Errorf("qa: prune screenshots: %w", err)
	}
	col := map[string]string{"passed": "passed", "failed": "failed"}[status]
	if col == "" {
		col = "blocked" // blocked and error both need a person
	}
	if _, err := tx.Exec(ctx, `UPDATE qa_runs SET done = done + 1, `+col+` = `+col+` + 1 WHERE id = $1`, runID); err != nil {
		return fmt.Errorf("qa: count result: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("qa: commit result: %w", err)
	}
	return nil
}
