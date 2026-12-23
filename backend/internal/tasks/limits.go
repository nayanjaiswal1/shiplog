package tasks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/kit/pagination"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// Task limits (contracts m3 §5.4): how many tasks run and how much memory
// they hold, per workspace and per person, and how many a person may queue.

// Limits are one task_limits row; nil = no limit at that level.
type Limits struct {
	MaxRunning   *int `json:"max_running"`
	MaxMemoryMiB *int `json:"max_memory_mib"`
	MaxQueued    *int `json:"max_queued"`
}

// Usage is what a workspace or person holds now.
type Usage struct {
	Running   int `json:"running"`
	MemoryMiB int `json:"memory_mib"`
	Queued    int `json:"queued"`
}

// InstanceLimits are the install's task settings.
type InstanceLimits struct {
	DefaultMemoryMiB int `json:"default_memory_mib"`
	MaxMemoryMiB     int `json:"max_memory_mib"`
	DefaultDiskMiB   int `json:"default_disk_mib"`
	MaxDiskMiB       int `json:"max_disk_mib"`
	MaxQueued        int `json:"max_queued"`
}

// MyLimits are the caller's effective limits and usage.
type MyLimits struct {
	Limits Limits `json:"limits"`
	Usage  Usage  `json:"usage"`
}

// LimitsView is GET /api/task-limits.
type LimitsView struct {
	Workspace Limits         `json:"workspace"`
	Instance  InstanceLimits `json:"instance"`
	Usage     Usage          `json:"usage"`
	Mine      MyLimits       `json:"mine"`
	CanEdit   bool           `json:"can_edit"`
	// InstallRunners: install runners may take the workspace's tasks
	// (milestone 4).
	InstallRunners bool `json:"install_runners"`
}

// PersonRef names a person with limits.
type PersonRef struct {
	ID    string `json:"id"`
	Login string `json:"login"`
}

// PersonLimits is a row of GET /api/task-limits/people.
type PersonLimits struct {
	User      PersonRef `json:"user"`
	Limits    Limits    `json:"limits"`
	Usage     Usage     `json:"usage"`
	UpdatedAt time.Time `json:"updated_at"`
}

// usageOf is the Usage of the tasks of workspace $1 matching cond.
func usageOf(cond string) string {
	return `SELECT count(*) FILTER (WHERE runner_id IS NOT NULL AND state <> 'closed'),
	               COALESCE(sum(memory_mib) FILTER (WHERE runner_id IS NOT NULL AND state <> 'closed'), 0),
	               count(*) FILTER (WHERE ` + queuedTask + `)
	        FROM tasks WHERE workspace_id = $1 AND ` + cond
}

// readLimits loads one row; a missing row is all nil.
func readLimits(ctx context.Context, q querier, workspaceID, userID string) (Limits, error) {
	var l Limits
	err := q.QueryRow(ctx,
		`SELECT max_running, max_memory_mib, max_queued FROM task_limits
		 WHERE workspace_id = $1 AND user_id IS NOT DISTINCT FROM $2::uuid`, workspaceID, nilIfEmpty(userID),
	).Scan(&l.MaxRunning, &l.MaxMemoryMiB, &l.MaxQueued)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return l, fmt.Errorf("tasks: read limits: %w", err)
	}
	return l, nil
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// TaskLimits returns the workspace's limits and usage and the caller's.
func (s *Service) TaskLimits(ctx context.Context, cur workspaces.Current, userID string) (LimitsView, error) {
	v := LimitsView{
		Instance: InstanceLimits{
			DefaultMemoryMiB: s.opts.Instance.MemoryMiB, MaxMemoryMiB: s.opts.Instance.MaxMemoryMiB,
			DefaultDiskMiB: s.opts.Instance.DiskMiB, MaxDiskMiB: s.opts.Instance.MaxDiskMiB, MaxQueued: s.opts.MaxQueued,
		},
		CanEdit: cur.CanManage(),
	}
	if err := s.pool.QueryRow(ctx, `SELECT install_runners FROM workspaces WHERE id = $1`, cur.ID).Scan(&v.InstallRunners); err != nil {
		return v, fmt.Errorf("tasks: workspace install runners: %w", err)
	}
	var err error
	if v.Workspace, err = readLimits(ctx, s.pool, cur.ID, ""); err != nil {
		return v, err
	}
	if v.Mine.Limits, err = readLimits(ctx, s.pool, cur.ID, userID); err != nil {
		return v, err
	}
	if v.Mine.Limits.MaxQueued == nil {
		q := s.opts.MaxQueued
		if v.Workspace.MaxQueued != nil {
			q = *v.Workspace.MaxQueued
		}
		v.Mine.Limits.MaxQueued = &q
	}
	if err := s.pool.QueryRow(ctx, usageOf("true"), cur.ID).Scan(&v.Usage.Running, &v.Usage.MemoryMiB, &v.Usage.Queued); err != nil {
		return v, fmt.Errorf("tasks: workspace usage: %w", err)
	}
	if err := s.pool.QueryRow(ctx, usageOf("created_by = $2"), cur.ID, userID).Scan(
		&v.Mine.Usage.Running, &v.Mine.Usage.MemoryMiB, &v.Mine.Usage.Queued); err != nil {
		return v, fmt.Errorf("tasks: my usage: %w", err)
	}
	return v, nil
}

// PeopleLimits returns one page of the workspace's person rows, newest
// change first.
func (s *Service) PeopleLimits(ctx context.Context, workspaceID string, p pagination.Params) (pagination.Page[PersonLimits], error) {
	p.Limit = min(p.Limit, PageSize)
	page, err := pagination.Query(ctx, s.pool, p, pagination.Keyset[PersonLimits]{
		Select: `SELECT l.user_id::text, u.login, l.max_running, l.max_memory_mib, l.max_queued, l.updated_at, x.running, x.mem, x.queued
		         FROM task_limits l JOIN users u ON u.id = l.user_id
		         CROSS JOIN LATERAL (` + usageOf("created_by = l.user_id") + `) AS x(running, mem, queued)
		         WHERE l.workspace_id = $1 AND l.user_id IS NOT NULL`,
		Args:    []any{workspaceID},
		TimeCol: "l.updated_at", IDCol: "l.user_id",
		Scan: func(r pgx.Rows) (PersonLimits, error) {
			var x PersonLimits
			return x, r.Scan(&x.User.ID, &x.User.Login, &x.Limits.MaxRunning, &x.Limits.MaxMemoryMiB, &x.Limits.MaxQueued,
				&x.UpdatedAt, &x.Usage.Running, &x.Usage.MemoryMiB, &x.Usage.Queued)
		},
		Key: func(x PersonLimits) (time.Time, string) { return x.UpdatedAt, x.User.ID },
	})
	if err != nil {
		return page, fmt.Errorf("tasks: people limits: %w", err)
	}
	if page.Items == nil {
		page.Items = []PersonLimits{}
	}
	return page, nil
}

// LimitsInput is a validated PUT /api/task-limits body; UserID "" is the
// workspace row.
type LimitsInput struct {
	UserID string
	Limits Limits
}

// Bounds of task_limits (its checks).
const (
	maxLimitRunning = 1000
	maxLimitQueued  = 1000
)

// limitsRangeProblems checks the ranges of a limits row.
func limitsRangeProblems(l Limits, fields map[string]string) {
	check := func(v *int, field string, hi int) {
		if v != nil && (*v < 0 || *v > hi) {
			fields[field] = fmt.Sprintf("Use a number from 0 to %d, or no limit.", hi)
		}
	}
	check(l.MaxRunning, "max_running", maxLimitRunning)
	check(l.MaxMemoryMiB, "max_memory_mib", maxMemoryMiB)
	check(l.MaxQueued, "max_queued", maxLimitQueued)
}

// SetLimits writes the workspace row or a member's row; owners and admins
// only.
func (s *Service) SetLimits(ctx context.Context, cur workspaces.Current, userID string, in LimitsInput) error {
	if !cur.CanManage() {
		return ErrForbidden
	}
	if in.UserID != "" {
		var member bool
		if err := s.pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2)`, cur.ID, in.UserID,
		).Scan(&member); err != nil {
			return fmt.Errorf("tasks: member check: %w", err)
		}
		if !member {
			return fieldError("user_id", "Choose a member of this workspace.")
		}
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO task_limits (workspace_id, user_id, max_running, max_memory_mib, max_queued, updated_by)
		 VALUES ($1, $2::uuid, $3, $4, $5, $6)
		 ON CONFLICT (workspace_id, user_id) DO UPDATE SET max_running = EXCLUDED.max_running,
		   max_memory_mib = EXCLUDED.max_memory_mib, max_queued = EXCLUDED.max_queued,
		   updated_by = EXCLUDED.updated_by, updated_at = now()`,
		cur.ID, nilIfEmpty(in.UserID), in.Limits.MaxRunning, in.Limits.MaxMemoryMiB, in.Limits.MaxQueued, userID); err != nil {
		return fmt.Errorf("tasks: save limits: %w", err)
	}
	return nil
}

// DeletePersonLimits removes a person's row; absent is fine.
func (s *Service) DeletePersonLimits(ctx context.Context, cur workspaces.Current, personID string) error {
	if !cur.CanManage() {
		return ErrForbidden
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM task_limits WHERE workspace_id = $1 AND user_id = $2`, cur.ID, personID); err != nil {
		return fmt.Errorf("tasks: delete limits: %w", err)
	}
	return nil
}

// SetInstallRunners lets install runners take the workspace's tasks, or
// stops them; owners and admins only. Claimed tasks stay where they are.
func (s *Service) SetInstallRunners(ctx context.Context, cur workspaces.Current, enabled bool) error {
	if !cur.CanManage() {
		return ErrForbidden
	}
	if _, err := s.pool.Exec(ctx, `UPDATE workspaces SET install_runners = $2 WHERE id = $1`, cur.ID, enabled); err != nil {
		return fmt.Errorf("tasks: set install runners: %w", err)
	}
	return nil
}

func (s *Service) limitRoutes(r chi.Router) {
	r.Get("/", s.handleGetLimits)
	r.Put("/", s.handlePutLimits)
	r.Put("/install-runners", s.handlePutInstallRunners)
	r.Get("/people", s.handlePeopleLimits)
	r.Delete("/people/{user_id}", s.handleDeletePersonLimits)
}

func (s *Service) handleGetLimits(w http.ResponseWriter, r *http.Request) {
	v, err := s.TaskLimits(r.Context(), workspaces.FromContext(r.Context()), uid(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, v)
}

func (s *Service) handlePeopleLimits(w http.ResponseWriter, r *http.Request) {
	p, ok := httputil.PageParams(w, r)
	if !ok {
		return
	}
	page, err := s.PeopleLimits(r.Context(), workspaces.FromContext(r.Context()).ID, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": page.Items, "next_cursor": page.NextCursor})
}

func (s *Service) handlePutLimits(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID       string `json:"user_id"`
		MaxRunning   *int   `json:"max_running"`
		MaxMemoryMiB *int   `json:"max_memory_mib"`
		MaxQueued    *int   `json:"max_queued"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	in := LimitsInput{UserID: strings.ToLower(req.UserID), Limits: Limits{MaxRunning: req.MaxRunning, MaxMemoryMiB: req.MaxMemoryMiB, MaxQueued: req.MaxQueued}}
	fields := map[string]string{}
	if in.UserID != "" && !users.ValidUUID(in.UserID) {
		fields["user_id"] = "Choose a member of this workspace."
	}
	limitsRangeProblems(in.Limits, fields)
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	if err := s.SetLimits(r.Context(), workspaces.FromContext(r.Context()), uid(r), in); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleDeletePersonLimits(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "user_id")
	if !users.ValidUUID(id) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return
	}
	if err := s.DeletePersonLimits(r.Context(), workspaces.FromContext(r.Context()), strings.ToLower(id)); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handlePutInstallRunners(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"enabled": "Choose on or off."})
		return
	}
	if err := s.SetInstallRunners(r.Context(), workspaces.FromContext(r.Context()), *req.Enabled); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
