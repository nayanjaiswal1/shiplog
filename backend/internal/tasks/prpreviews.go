package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/jobs"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// PR previews (contracts m5 §3.3): the sync job, fork approval and the
// project switch.

var (
	errNotFork = errors.New("tasks: not a fork PR preview")
	errStale   = errors.New("tasks: not the PR's head")
)

// skipPreview reports whether the PR is labelled to get no preview.
func skipPreview(labels []string) bool {
	return slices.Contains(labels, "no preview") || slices.Contains(labels, "no-preview")
}

// prPreviewJob brings one PR's tasks in line with GitHub, in every
// workspace of the installation that holds the repo. It reads the PR
// itself, so events may arrive in any order.
func (s *Service) prPreviewJob(ctx context.Context, j jobs.Job) error {
	var in ghsync.PRPreviewJob
	if err := json.Unmarshal(j.Payload, &in); err != nil || in.Repo == "" || in.Number <= 0 || in.Installation <= 0 {
		return jobs.Permanent(fmt.Errorf("bad payload %s: %v", j.Payload, err))
	}
	rows, err := s.pool.Query(ctx,
		`SELECT w.id::text FROM workspaces w
		 WHERE w.github_installation_id = $1 AND w.github_suspended_at IS NULL AND (
		   EXISTS (SELECT 1 FROM projects p JOIN repos r ON r.project_id = p.id
		           WHERE p.workspace_id = w.id AND lower(r.full_name) = $2)
		   OR EXISTS (SELECT 1 FROM tasks t WHERE t.workspace_id = w.id AND t.repo = $2 AND t.pr_number = $3))
		 ORDER BY w.id`, in.Installation, in.Repo, in.Number)
	if err != nil {
		return fmt.Errorf("workspaces of the installation: %w", err)
	}
	wss, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("scan workspaces: %w", err)
	}
	var pr *gitprovider.PR
	for _, ws := range wss {
		if pr == nil {
			prov, err := s.provider(ctx, ws)
			if errors.Is(err, gitprovider.ErrNoApp) {
				continue
			}
			if err != nil {
				return err
			}
			got, err := prov.GetPR(ctx, in.Repo, in.Number)
			switch {
			case errors.Is(err, gitprovider.ErrNotFound):
				got = gitprovider.PR{Repo: in.Repo, Number: in.Number, State: gitprovider.PRClosed, Labels: []string{}}
			case err != nil:
				return fmt.Errorf("read pr: %w", err)
			}
			got.Repo = in.Repo
			pr = &got
		}
		if err := s.syncPR(ctx, ws, *pr); err != nil {
			return err
		}
	}
	return nil
}

// syncPR applies a PR to one workspace's tasks, in one transaction.
func (s *Service) syncPR(ctx context.Context, workspaceID string, pr gitprovider.PR) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin pr sync: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	owned, err := s.syncOwnedPR(ctx, tx, workspaceID, pr)
	if err != nil {
		return err
	}
	if owned {
		// A PR a task opened never gets a separate preview.
		if err := deletePRPreviews(ctx, tx, `workspace_id = $1 AND repo = $2 AND pr_number = $3`, workspaceID, pr.Repo, pr.Number); err != nil {
			return err
		}
		return commitTx(ctx, tx)
	}
	rows, err := tx.Query(ctx,
		`SELECT p.id::text, p.slug, p.pr_previews FROM projects p JOIN repos r ON r.project_id = p.id
		 WHERE p.workspace_id = $1 AND lower(r.full_name) = $2 ORDER BY p.id`, workspaceID, pr.Repo)
	if err != nil {
		return fmt.Errorf("projects of the repo: %w", err)
	}
	type project struct {
		id, slug string
		on       bool
	}
	ps, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (project, error) {
		var p project
		return p, r.Scan(&p.id, &p.slug, &p.on)
	})
	if err != nil {
		return fmt.Errorf("scan projects: %w", err)
	}
	want := pr.State == gitprovider.PROpen && !skipPreview(pr.Labels)
	for _, p := range ps {
		if err := s.syncPreview(ctx, tx, workspaceID, p.id, p.slug, pr, want && p.on); err != nil {
			return err
		}
	}
	return commitTx(ctx, tx)
}

func commitTx(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit pr sync: %w", err)
	}
	return nil
}

// syncOwnedPR updates the kind task task that owns the PR (by number, or
// for a same-repo PR by its branch) and reports whether there is one. A
// closed or merged PR deletes the task's preview; the record stays.
func (s *Service) syncOwnedPR(ctx context.Context, tx pgx.Tx, workspaceID string, pr gitprovider.PR) (bool, error) {
	var id, url, state, desired string
	var number *int
	err := tx.QueryRow(ctx,
		`SELECT id::text, pr_number, pr_url, pr_state, desired FROM tasks
		 WHERE workspace_id = $1 AND repo = $2 AND kind = 'task'
		   AND (pr_number = $3 OR ($4 AND pr_number IS NULL AND branch = $5 AND branch <> '' AND state <> 'closed'))
		 ORDER BY pr_number NULLS LAST LIMIT 1 FOR UPDATE`,
		workspaceID, pr.Repo, pr.Number, !pr.Fork && pr.HeadRef != "", pr.HeadRef).Scan(&id, &number, &url, &state, &desired)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("task of the pr: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET pr_number = $2, pr_url = $3, pr_state = $4, pr_head_sha = COALESCE(NULLIF($5, ''), pr_head_sha), updated_at = now()
		 WHERE id = $1`, id, pr.Number, cutBytes(pr.URL, 500), pr.State, pr.HeadSHA); err != nil {
		return false, fmt.Errorf("store pr of task: %w", err)
	}
	changed := number == nil || url != pr.URL || state != pr.State
	if pr.State != gitprovider.PROpen && desired == runnerapi.DesiredRunning {
		if err := markDeleted(ctx, tx, id); err != nil {
			return false, err
		}
		changed = true
	}
	if changed {
		if err := enqueueComment(ctx, tx, id); err != nil {
			return false, err
		}
	}
	return true, nil
}

// deletePRPreviews deletes the running kind pr tasks matching where (on
// table tasks) and queues their comments ("removed").
func deletePRPreviews(ctx context.Context, tx pgx.Tx, where string, args ...any) error {
	rows, err := tx.Query(ctx, `SELECT id::text FROM tasks WHERE kind = 'pr' AND desired = 'running' AND `+where+` FOR UPDATE`, args...)
	if err != nil {
		return fmt.Errorf("pr previews: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("scan pr previews: %w", err)
	}
	for _, id := range ids {
		if err := markDeleted(ctx, tx, id); err != nil {
			return err
		}
		if err := enqueueComment(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// syncPreview makes the project's kind pr task of the PR match want: made,
// moved to a new head (same repo), waiting for approval (fork) or deleted.
func (s *Service) syncPreview(ctx context.Context, tx pgx.Tx, workspaceID, projectID, slug string, pr gitprovider.PR, want bool) error {
	var id, head string
	err := tx.QueryRow(ctx,
		`SELECT id::text, pr_head_sha FROM tasks
		 WHERE project_id = $1 AND repo = $2 AND pr_number = $3 AND kind = 'pr' AND desired = 'running' FOR UPDATE`,
		projectID, pr.Repo, pr.Number).Scan(&id, &head)
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("pr preview: %w", err)
	}
	title := truncate("PR #"+strconv.Itoa(pr.Number)+": "+pr.Title, 200)
	switch {
	case !exists && !want:
		return nil
	case exists && !want:
		if _, err := tx.Exec(ctx, `UPDATE tasks SET pr_state = $2, pr_url = $3 WHERE id = $1`, id, pr.State, cutBytes(pr.URL, 500)); err != nil {
			return fmt.Errorf("store pr state: %w", err)
		}
		return deletePRPreviews(ctx, tx, `id = $1`, id)
	case !exists:
		return s.createPreview(ctx, tx, workspaceID, projectID, slug, title, pr)
	}
	if _, err := tx.Exec(ctx, `UPDATE tasks SET title = $2, pr_url = $3, pr_state = $4, updated_at = now() WHERE id = $1`,
		id, title, cutBytes(pr.URL, 500), pr.State); err != nil {
		return fmt.Errorf("update pr preview: %w", err)
	}
	if pr.HeadSHA == "" || pr.HeadSHA == head {
		return nil
	}
	if pr.Fork {
		// A fork's new head waits for an owner or admin (approve-commit).
		if _, err := tx.Exec(ctx, `UPDATE tasks SET pr_head_sha = $2, updated_at = now() WHERE id = $1`, id, pr.HeadSHA); err != nil {
			return fmt.Errorf("store fork head: %w", err)
		}
		return enqueueComment(ctx, tx, id)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET commit_sha = $2, pr_head_sha = $2, generation = nextval('task_generation_seq'), updated_at = now()
		 WHERE id = $1`, id, pr.HeadSHA); err != nil {
		return fmt.Errorf("move pr preview: %w", err)
	}
	return nil
}

// createPreview makes a PR's preview task: full stack, no agent, the
// project default template's other settings.
func (s *Service) createPreview(ctx context.Context, tx pgx.Tx, workspaceID, projectID, slug, title string, pr gitprovider.PR) error {
	if !commitRE.MatchString(pr.HeadSHA) {
		return fmt.Errorf("pr %s#%d has no head commit", pr.Repo, pr.Number)
	}
	layers, _, _, err := s.templateLayers(ctx, workspaceID, projectID, "")
	if err != nil {
		return err
	}
	settings, sources, err := plan.Merge(s.opts.Instance, layers...)
	if err != nil {
		// A stored default that no longer passes must not stop previews.
		if settings, sources, err = plan.Merge(s.opts.Instance); err != nil {
			return fmt.Errorf("built-in settings: %w", err)
		}
	}
	settings.Agent, settings.Type = "", runnerapi.TypeFull
	if _, err := tx.Exec(ctx, `SELECT 1 FROM workspaces WHERE id = $1 FOR UPDATE`, workspaceID); err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}
	pr.URL = cutBytes(pr.URL, 500)
	id, err := s.insertTask(ctx, tx, newTask{
		workspaceID: workspaceID, projectID: projectID, slug: slug, kind: runnerapi.KindPR, title: title,
		repo: pr.Repo, ref: "pull/" + strconv.Itoa(pr.Number), commit: pr.HeadSHA, settings: settings, sources: sources, pr: &pr,
	})
	if err != nil {
		return err
	}
	return enqueueComment(ctx, tx, id)
}

var commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ApproveCommit lets a fork PR's preview run the PR's current head
// (owners and admins).
func (s *Service) ApproveCommit(ctx context.Context, cur workspaces.Current, userID, id, sha string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	var kind, desired, head string
	var fork bool
	err = tx.QueryRow(ctx,
		`SELECT t.kind, t.desired, t.pr_fork, t.pr_head_sha FROM tasks t LEFT JOIN projects p ON p.id = t.project_id
		 WHERE `+visibleTask+` AND t.id = $4 FOR UPDATE OF t`,
		cur.ID, userID, cur.CanManage(), id).Scan(&kind, &desired, &fork, &head)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load for approve commit: %w", err)
	}
	switch {
	case !cur.CanManage():
		return ErrForbidden
	case kind != runnerapi.KindPR || !fork:
		return errNotFork
	case desired != runnerapi.DesiredRunning:
		return errTaskClosed
	case sha != head:
		return errStale
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET commit_sha = pr_head_sha, pr_approved_sha = pr_head_sha, pr_approved_by = $2,
		        generation = nextval('task_generation_seq'), updated_at = now() WHERE id = $1`, id, userID); err != nil {
		return fmt.Errorf("tasks: approve commit: %w", err)
	}
	if err := enqueueComment(ctx, tx, id); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit approve commit: %w", err)
	}
	return nil
}

// PRPreviews is GET /api/projects/{slug}/pr-previews.
type PRPreviews struct {
	Enabled bool `json:"enabled"`
	CanEdit bool `json:"can_edit"`
}

func (s *Service) previewProject(ctx context.Context, cur workspaces.Current, userID, slug string) (string, error) {
	p, err := s.projects.Get(ctx, cur.ID, userID, slug)
	if errors.Is(err, projects.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("tasks: project: %w", err)
	}
	return p.ID, nil
}

// GetPRPreviews reports whether the project's PRs get previews.
func (s *Service) GetPRPreviews(ctx context.Context, cur workspaces.Current, userID, slug string) (PRPreviews, error) {
	projectID, err := s.previewProject(ctx, cur, userID, slug)
	if err != nil {
		return PRPreviews{}, err
	}
	out := PRPreviews{CanEdit: cur.CanManage()}
	if err := s.pool.QueryRow(ctx, `SELECT pr_previews FROM projects WHERE id = $1 AND workspace_id = $2`, projectID, cur.ID).
		Scan(&out.Enabled); err != nil {
		return out, fmt.Errorf("tasks: pr previews: %w", err)
	}
	return out, nil
}

// SetPRPreviews turns the project's PR previews on or off (owners and
// admins); off deletes its PR preview tasks. On lists the project's repos'
// open PRs right away and queues their previews, since turning it on sends
// no webhook and the one-minute check may be off.
func (s *Service) SetPRPreviews(ctx context.Context, cur workspaces.Current, userID, slug string, on bool) error {
	projectID, err := s.previewProject(ctx, cur, userID, slug)
	if err != nil {
		return err
	}
	if !cur.CanManage() {
		return ErrForbidden
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE projects SET pr_previews = $3 WHERE id = $1 AND workspace_id = $2`, projectID, cur.ID, on); err != nil {
		return fmt.Errorf("tasks: set pr previews: %w", err)
	}
	if !on {
		if err := deletePRPreviews(ctx, tx, `project_id = $1`, projectID); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit pr previews: %w", err)
	}
	if on {
		s.checkProjectPRs(ctx, cur.ID, projectID)
	}
	return nil
}

// checkProjectPRs queues a preview sync of each open PR of the project's
// repos. The switch is already saved, so a GitHub error is only logged:
// the one-minute check (keyed on the previews flag) catches up.
func (s *Service) checkProjectPRs(ctx context.Context, workspaceID, projectID string) {
	rows, err := s.pool.Query(ctx,
		`SELECT w.github_installation_id, lower(r.full_name) FROM repos r JOIN workspaces w ON w.id = $2
		 WHERE r.project_id = $1 AND w.github_installation_id IS NOT NULL AND w.github_suspended_at IS NULL
		 ORDER BY 2 LIMIT $3`, projectID, workspaceID, maxCheckRepos)
	if err != nil {
		slog.Warn("tasks: repos of pr previews", "error", err)
		return
	}
	type repo struct {
		inst int64
		name string
	}
	repos, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (repo, error) {
		var x repo
		return x, r.Scan(&x.inst, &x.name)
	})
	if err != nil {
		slog.Warn("tasks: repos of pr previews", "error", err)
		return
	}
	for _, r := range repos {
		if _, err := s.checkRepo(ctx, r.inst, r.name, workspaceID, true, ""); err != nil {
			slog.Warn("tasks: open prs of a repo", "repo", r.name, "error", err)
		}
	}
}

// HTTP handlers.

func (s *Service) handleApproveCommit(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req struct {
		SHA string `json:"sha"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	if !commitRE.MatchString(req.SHA) {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"sha": "Give the commit's 40-character id."})
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.ApproveCommit(r.Context(), cur, uid(r), id, req.SHA); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func slugParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	slug := chi.URLParam(r, "slug")
	if !manifest.ValidSlug(slug) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return "", false
	}
	return slug, true
}

func (s *Service) handleGetPRPreviews(w http.ResponseWriter, r *http.Request) {
	slug, ok := slugParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	out, err := s.GetPRPreviews(r.Context(), cur, uid(r), slug)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) handlePutPRPreviews(w http.ResponseWriter, r *http.Request) {
	slug, ok := slugParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"enabled": "Say true or false."})
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.SetPRPreviews(r.Context(), cur, uid(r), slug, *req.Enabled); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
