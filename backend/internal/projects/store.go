// Package projects stores projects and the repos attached to them. Every
// query is scoped to the owning user.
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

	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/db"
)

var (
	// ErrNotFound means no such project for this owner.
	ErrNotFound = errors.New("projects: not found")
	// ErrExists means the slug is taken for this owner.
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
	ID       string            `json:"id"`
	Slug     string            `json:"slug"`
	Name     string            `json:"name"`
	Settings manifest.Settings `json:"settings"`
	Repos    []Repo            `json:"repos"`
	LastSync *SyncRun          `json:"last_sync"`
}

// Summary is a list row.
type Summary struct {
	Slug      string     `json:"slug"`
	Name      string     `json:"name"`
	Repos     []string   `json:"repos"`
	SyncedAt  *time.Time `json:"synced_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// List returns one page of the owner's projects ordered by slug, plus the
// cursor for the next page ("" on the last).
func (s *Store) List(ctx context.Context, ownerID, after string) ([]Summary, string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT p.slug, p.name, p.created_at,
		        COALESCE(array_agg(r.full_name ORDER BY r.full_name) FILTER (WHERE r.id IS NOT NULL), '{}'),
		        max(r.synced_at)
		 FROM projects p LEFT JOIN repos r ON r.project_id = p.id
		 WHERE p.owner_id = $1 AND p.slug > $2
		 GROUP BY p.id ORDER BY p.slug LIMIT $3`,
		ownerID, after, PageSize+1)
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

// Get loads a project by slug for its owner.
func (s *Store) Get(ctx context.Context, ownerID, slug string) (Project, error) {
	var p Project
	var settings []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, slug, name, settings FROM projects WHERE owner_id = $1 AND slug = $2`, ownerID, slug,
	).Scan(&p.ID, &p.Slug, &p.Name, &settings)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("projects: get: %w", err)
	}
	if err := json.Unmarshal(settings, &p.Settings); err != nil {
		return Project{}, fmt.Errorf("projects: decode settings: %w", err)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, full_name, default_branch, synced_at FROM repos WHERE project_id = $1 ORDER BY full_name`, p.ID)
	if err != nil {
		return Project{}, fmt.Errorf("projects: repos: %w", err)
	}
	p.Repos, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Repo, error) {
		var x Repo
		return x, r.Scan(&x.ID, &x.FullName, &x.DefaultBranch, &x.SyncedAt)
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
func (s *Store) Save(ctx context.Context, ownerID string, p manifest.Project, replace bool) error {
	settings, err := json.Marshal(p.Settings())
	if err != nil {
		return fmt.Errorf("projects: encode settings: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("projects: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	q := `INSERT INTO projects (owner_id, slug, name, settings) VALUES ($1, $2, $3, $4) RETURNING id::text`
	if replace {
		q = `INSERT INTO projects (owner_id, slug, name, settings) VALUES ($1, $2, $3, $4)
		     ON CONFLICT (owner_id, slug) DO UPDATE SET name = EXCLUDED.name, settings = EXCLUDED.settings
		     RETURNING id::text`
	}
	var id string
	if err := tx.QueryRow(ctx, q, ownerID, p.Slug, p.Name, settings).Scan(&id); err != nil {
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
