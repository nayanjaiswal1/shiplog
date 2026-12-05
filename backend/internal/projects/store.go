// Package projects stores projects and the repos attached to them. Projects
// belong to a workspace; reads are scoped to a member of it and show only the
// projects whose every repo the member can read on GitHub (repo_access,
// mirrored by package workspaces).
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
)

var (
	// ErrNotFound means no such project visible to this member.
	ErrNotFound = errors.New("projects: not found")
	// ErrExists means the slug is taken in this workspace.
	ErrExists = errors.New("projects: slug already exists")
	// ErrRepoExists means the repo is already attached.
	ErrRepoExists = errors.New("projects: repo already attached")
	// ErrTooManyRepos means the project is at manifest.MaxRepos.
	ErrTooManyRepos = errors.New("projects: too many repos")
)

// PageSize bounds list endpoints.
const PageSize = 50

// Store reads and writes projects.
type Store struct{ pool *pgxpool.Pool }

// NewStore returns a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Repo is a repo attached to a project.
type Repo struct {
	ID            string     `json:"id"`
	FullName      string     `json:"full_name"`
	DefaultBranch string     `json:"default_branch"`
	SyncedAt      *time.Time `json:"synced_at"`
	// Webhook-driven sync (workspaces linked to the GitHub App).
	EventAt      *time.Time `json:"event_at"`
	LiveSyncedAt *time.Time `json:"live_synced_at"`
	LiveError    string     `json:"live_error"`
}

// SyncRun is one sync of a project.
type SyncRun struct {
	ID         int64          `json:"id"`
	Status     string         `json:"status"`
	Error      string         `json:"error"`
	Stats      map[string]int `json:"stats"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt *time.Time     `json:"finished_at"`
}

// Project is a project with its repos and latest sync.
type Project struct {
	ID          string            `json:"id"`
	WorkspaceID string            `json:"-"`
	Slug        string            `json:"slug"`
	Name        string            `json:"name"`
	Settings    manifest.Settings `json:"settings"`
	Repos       []Repo            `json:"repos"`
	LastSync    *SyncRun          `json:"last_sync"`
	// Live means GitHub webhooks reach this project: its workspace is linked
	// to a GitHub App installation that is not suspended.
	Live bool `json:"live"`
}

// Summary is a list row.
type Summary struct {
	Slug      string     `json:"slug"`
	Name      string     `json:"name"`
	Repos     []string   `json:"repos"`
	SyncedAt  *time.Time `json:"synced_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// visible is the SQL condition for "member $2 of workspace $1 may see
// project p": a member, able to read every repo of the project on GitHub.
const visible = `p.workspace_id = $1
	AND EXISTS (SELECT 1 FROM workspace_members m WHERE m.workspace_id = $1 AND m.user_id = $2)
	AND NOT EXISTS (
	  SELECT 1 FROM repos vr WHERE vr.project_id = p.id AND NOT EXISTS (
	    SELECT 1 FROM repo_access a WHERE a.user_id = $2 AND a.full_name = lower(vr.full_name) AND a.readable))`

// List returns one page of the projects in a workspace that the user may
// see, ordered by slug, plus the cursor for the next page ("" on the last).
func (s *Store) List(ctx context.Context, workspaceID, userID, after string) ([]Summary, string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT p.slug, p.name, p.created_at,
		        COALESCE(array_agg(r.full_name ORDER BY r.full_name) FILTER (WHERE r.id IS NOT NULL), '{}'),
		        max(r.synced_at)
		 FROM projects p LEFT JOIN repos r ON r.project_id = p.id
		 WHERE `+visible+` AND p.slug > $3
		 GROUP BY p.id ORDER BY p.slug LIMIT $4`,
		workspaceID, userID, after, PageSize+1)
	if err != nil {
		return nil, "", fmt.Errorf("projects: list: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Summary, error) {
		var p Summary
		return p, r.Scan(&p.Slug, &p.Name, &p.CreatedAt, &p.Repos, &p.SyncedAt)
	})
	if err != nil {
		return nil, "", fmt.Errorf("projects: scan list: %w", err)
	}
	next := ""
	if len(items) > PageSize {
		items = items[:PageSize]
		next = items[PageSize-1].Slug
	}
	return items, next, nil
}

// Get loads a project by slug for a member who may see it.
func (s *Store) Get(ctx context.Context, workspaceID, userID, slug string) (Project, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`SELECT p.id::text FROM projects p WHERE `+visible+` AND p.slug = $3`, workspaceID, userID, slug,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("projects: get: %w", err)
	}
	return s.ByID(ctx, id)
}

// ByID loads a project without a membership check, for background workers
// acting on a project they were queued for. Request paths use Get.
func (s *Store) ByID(ctx context.Context, id string) (Project, error) {
	var p Project
	var settings []byte
	err := s.pool.QueryRow(ctx,
		`SELECT p.id::text, p.workspace_id::text, p.slug, p.name, p.settings,
		        w.github_installation_id IS NOT NULL AND w.github_suspended_at IS NULL
		 FROM projects p JOIN workspaces w ON w.id = p.workspace_id WHERE p.id = $1`, id,
	).Scan(&p.ID, &p.WorkspaceID, &p.Slug, &p.Name, &settings, &p.Live)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("projects: load: %w", err)
	}
	if err := json.Unmarshal(settings, &p.Settings); err != nil {
		return Project{}, fmt.Errorf("projects: decode settings: %w", err)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, full_name, default_branch, synced_at, event_at, live_synced_at, live_error
		 FROM repos WHERE project_id = $1 ORDER BY full_name`, p.ID)
	if err != nil {
		return Project{}, fmt.Errorf("projects: repos: %w", err)
	}
	p.Repos, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Repo, error) {
		var x Repo
		return x, r.Scan(&x.ID, &x.FullName, &x.DefaultBranch, &x.SyncedAt, &x.EventAt, &x.LiveSyncedAt, &x.LiveError)
	})
	if err != nil {
		return Project{}, fmt.Errorf("projects: scan repos: %w", err)
	}
	var run SyncRun
	var stats []byte
	err = s.pool.QueryRow(ctx,
		`SELECT id, status, error, stats, started_at, finished_at FROM sync_runs
		 WHERE project_id = $1 ORDER BY id DESC LIMIT 1`, p.ID,
	).Scan(&run.ID, &run.Status, &run.Error, &stats, &run.StartedAt, &run.FinishedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return Project{}, fmt.Errorf("projects: last sync: %w", err)
	default:
		if err := json.Unmarshal(stats, &run.Stats); err != nil {
			return Project{}, fmt.Errorf("projects: decode stats: %w", err)
		}
		p.LastSync = &run
	}
	return p, nil
}

// Save creates the project, or with replace=true updates an existing one
// (name, settings) and makes its repo set equal to p.Repos. Removing a repo
// drops its synced facts, which a sync can rebuild from GitHub.
func (s *Store) Save(ctx context.Context, workspaceID string, p manifest.Project, replace bool) error {
	settings, err := json.Marshal(p.Settings())
	if err != nil {
		return fmt.Errorf("projects: encode settings: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("projects: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	q := `INSERT INTO projects (workspace_id, slug, name, settings) VALUES ($1, $2, $3, $4) RETURNING id::text`
	if replace {
		q = `INSERT INTO projects (workspace_id, slug, name, settings) VALUES ($1, $2, $3, $4)
		     ON CONFLICT (workspace_id, slug) DO UPDATE SET name = EXCLUDED.name, settings = EXCLUDED.settings
		     RETURNING id::text`
	}
	var id string
	if err := tx.QueryRow(ctx, q, workspaceID, p.Slug, p.Name, settings).Scan(&id); err != nil {
		if db.IsUniqueViolation(err) {
			return ErrExists
		}
		return fmt.Errorf("projects: save: %w", err)
	}
	lower := make([]string, len(p.Repos))
	for i, r := range p.Repos {
		lower[i] = strings.ToLower(r)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM repos WHERE project_id = $1 AND NOT (lower(full_name) = ANY($2))`, id, lower); err != nil {
		return fmt.Errorf("projects: prune repos: %w", err)
	}
	for _, r := range p.Repos {
		if _, err := tx.Exec(ctx,
			`INSERT INTO repos (project_id, full_name) VALUES ($1, $2) ON CONFLICT (project_id, lower(full_name)) DO NOTHING`, id, r,
		); err != nil {
			return fmt.Errorf("projects: add repo: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("projects: commit: %w", err)
	}
	return nil
}

// AddRepo attaches a repo.
func (s *Store) AddRepo(ctx context.Context, projectID, fullName string) error {
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO repos (project_id, full_name) SELECT $1, $2
		 WHERE (SELECT count(*) FROM repos WHERE project_id = $1) < $3`, projectID, fullName, manifest.MaxRepos)
	if db.IsUniqueViolation(err) {
		return ErrRepoExists
	}
	if err != nil {
		return fmt.Errorf("projects: add repo: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTooManyRepos
	}
	return nil
}

// RemoveRepo detaches a repo (and its facts); false when not attached.
func (s *Store) RemoveRepo(ctx context.Context, projectID, repoID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM repos WHERE id = $1 AND project_id = $2`, repoID, projectID)
	if err != nil {
		return false, fmt.Errorf("projects: remove repo: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
