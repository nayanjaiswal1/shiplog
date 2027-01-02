package tasks

// Milestone 6: agent switch with handover, sleep (keep), the runner's clone
// token, waiting-workspace targets and the preview cache
// (openspec/changes/m6/contracts.md).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// errNotAsleep: Keep is only for a sleeping task.
var errNotAsleep = errors.New("tasks: not asleep")

// Handover bounds (contracts m6 §3.3).
const (
	handoverFirst   = 2000 // bytes of the original request
	handoverLater   = 300  // bytes of each later message
	handoverLaterN  = 10   // later messages, the newest
	handoverReply   = 2000 // bytes of the previous agent's last reply
	handoverChanges = 100  // changed files
)

// switchAgent makes next the task's agent in the caller's transaction (the
// task row locked): settings.agent with source "task" and no session. prev
// is the agent that ran the task so far ("" = none). It refuses while a
// message is queued or running and returns the handover for the next
// message ("" when there is nothing to hand over).
func switchAgent(ctx context.Context, tx pgx.Tx, taskID, prev, next string) (string, error) {
	var busy bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM task_messages WHERE task_id = $1 AND status IN ('queued', 'running'))`, taskID).Scan(&busy); err != nil {
		return "", fmt.Errorf("tasks: agent busy check: %w", err)
	}
	if busy {
		return "", errAgentBusy
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET settings = jsonb_set(settings, '{agent}', to_jsonb($2::text)),
		        sources = jsonb_set(sources, '{agent}', to_jsonb($3::text)), agent_session = ''
		 WHERE id = $1`, taskID, next, plan.SourceTask); err != nil {
		return "", fmt.Errorf("tasks: switch agent: %w", err)
	}
	if prev == "" || prev == next {
		return "", nil
	}
	return buildHandover(ctx, tx, taskID, prev)
}

// handoverParts is what a handover says; empty parts are left out.
type handoverParts struct {
	prevLabel string // "Claude Code" or "Codex"
	first     string
	later     []string
	reply     string
	changes   []string
}

// buildHandover reads what happened so far on the task under prev.
func buildHandover(ctx context.Context, tx pgx.Tx, taskID, prev string) (string, error) {
	h := handoverParts{prevLabel: agentInfo[prev].label}
	rows, err := tx.Query(ctx,
		`(SELECT id, body FROM task_messages WHERE task_id = $1 ORDER BY id LIMIT 1)
		 UNION ALL
		 (SELECT id, body FROM task_messages WHERE task_id = $1
		    AND id > (SELECT min(id) FROM task_messages WHERE task_id = $1) ORDER BY id DESC LIMIT $2)
		 ORDER BY id`, taskID, handoverLaterN)
	if err != nil {
		return "", fmt.Errorf("tasks: handover messages: %w", err)
	}
	var id int64
	var body string
	n := 0
	if _, err := pgx.ForEachRow(rows, []any{&id, &body}, func() error {
		if n == 0 {
			h.first = body
		} else {
			h.later = append(h.later, body)
		}
		n++
		return nil
	}); err != nil {
		return "", fmt.Errorf("tasks: scan handover messages: %w", err)
	}
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(e.body->>'text', '') FROM task_agent_events e
		 WHERE e.message_id = (SELECT id FROM task_messages WHERE task_id = $1 AND agent = $2 AND status = 'done' ORDER BY id DESC LIMIT 1)
		   AND e.kind = 'message'
		 ORDER BY e.idx DESC LIMIT 1`, taskID, prev).Scan(&h.reply)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("tasks: handover reply: %w", err)
	}
	var changes []runnerapi.FileChange
	if err := tx.QueryRow(ctx, `SELECT changes FROM tasks WHERE id = $1`, taskID).Scan(&changes); err != nil {
		return "", fmt.Errorf("tasks: handover changes: %w", err)
	}
	for _, c := range changes[:min(len(changes), handoverChanges)] {
		h.changes = append(h.changes, c.Path)
	}
	return h.text(), nil
}

// text renders the handover (contracts m6 §3.3), at most
// runnerapi.MaxHandover bytes, cut on a character boundary.
func (h handoverParts) text() string {
	var b strings.Builder
	b.WriteString("You are taking over this task from " + h.prevLabel + ". Its session cannot move to you, so this is what happened so far.")
	if h.first != "" {
		b.WriteString("\n\nOriginal request:\n" + cutBytes(h.first, handoverFirst))
	}
	if len(h.later) > 0 {
		b.WriteString("\n\nLater messages, oldest first:")
		for _, m := range h.later {
			b.WriteString("\n- " + cutBytes(m, handoverLater))
		}
	}
	if h.reply != "" {
		b.WriteString("\n\nLast reply of " + h.prevLabel + ":\n" + cutBytes(h.reply, handoverReply))
	}
	if len(h.changes) > 0 {
		b.WriteString("\n\nChanged files:")
		for _, p := range h.changes {
			b.WriteString("\n- " + p)
		}
	}
	return cutBytes(b.String(), runnerapi.MaxHandover)
}

// askDelete: the task has slept for runnerapi.AskDeleteAfter and the
// caller may delete it.
func askDelete(asleepSince *time.Time, canDelete bool, now time.Time) bool {
	return canDelete && asleepSince != nil && now.Sub(*asleepSince) >= runnerapi.AskDeleteAfter
}

// Keep restarts a sleeping task's 14 days before the dashboard asks again
// whether to delete it. Who may delete the task may keep it.
func (s *Service) Keep(ctx context.Context, cur workspaces.Current, userID, id string) error {
	var createdBy *string
	var state string
	err := s.pool.QueryRow(ctx,
		`SELECT t.created_by::text, t.state FROM tasks t LEFT JOIN projects p ON p.id = t.project_id
		 WHERE `+visibleTask+` AND t.id = $4`, cur.ID, userID, cur.CanManage(), id).Scan(&createdBy, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load for keep: %w", err)
	}
	if !cur.CanManage() && (createdBy == nil || *createdBy != userID) {
		return ErrForbidden
	}
	tag, err := s.pool.Exec(ctx, `UPDATE tasks SET asleep_since = now() WHERE id = $1 AND state = 'asleep'`, id)
	if err != nil {
		return fmt.Errorf("tasks: keep: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errNotAsleep
	}
	return nil
}

func (s *Service) handleKeep(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.Keep(r.Context(), cur, uid(r), id); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// CloneToken mints a read-only token for one repo of a project the runner
// may serve, for its bare repo cache (contracts m6 §5.2). It is never
// logged or stored.
func (s *Service) CloneToken(ctx context.Context, c caller, req runnerapi.CloneTokenRequest) (runnerapi.CloneToken, error) {
	var none runnerapi.CloneToken
	repo := strings.ToLower(req.Repo)
	if !users.ValidUUID(req.Project) || !manifest.ValidRepo(repo) {
		return none, badReport("project must be a project id and repo owner/name")
	}
	var workspaceID string
	err := s.pool.QueryRow(ctx,
		`SELECT p.workspace_id::text FROM projects p JOIN workspaces w ON w.id = p.workspace_id
		 WHERE p.id = $1 AND (p.workspace_id = $2::uuid OR ($2::uuid IS NULL AND w.install_runners))
		   AND EXISTS (SELECT 1 FROM repos r WHERE r.project_id = p.id AND lower(r.full_name) = $3)`,
		strings.ToLower(req.Project), nilIfEmpty(c.WorkspaceID), repo).Scan(&workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, ErrNotFound
	}
	if err != nil {
		return none, fmt.Errorf("tasks: load project for clone token: %w", err)
	}
	prov, err := s.provider(ctx, workspaceID)
	if err != nil {
		return none, err
	}
	tok, err := prov.CloneToken(ctx, repo)
	if err != nil {
		return none, fmt.Errorf("tasks: clone token: %w", err)
	}
	return runnerapi.CloneToken{Token: tok.Token, ExpiresAt: tok.ExpiresAt, Username: tok.Username, Remote: tok.Remote}, nil
}

func (s *Service) handleRunnerCloneToken(w http.ResponseWriter, r *http.Request) {
	var req runnerapi.CloneTokenRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	tok, err := s.CloneToken(r.Context(), runnerFrom(r.Context()), req)
	if err != nil {
		writeRunnerErr(w, err)
		return
	}
	writeBare(w, http.StatusOK, tok)
}

// poolWindow is how recently the runner must have claimed a task of a
// project for it to keep waiting workspaces of it.
const poolWindow = 24 * time.Hour

// poolTargets lists the projects the runner keeps waiting workspaces for
// (contracts m6 §3.7): those of its kind task tasks with an agent from the
// last day, newest first, at most runnerapi.MaxPoolTargets, each with the
// repo and base branch of its newest such task. Never nil.
//
// ponytail: a task's created_at stands in for its claim time (tasks have
// no claimed_at); queued tasks are claimed within seconds, so a target may
// stay up to a long queue wait past the day. Add claimed_at if it matters.
func (s *Service) poolTargets(ctx context.Context, c caller) ([]runnerapi.PoolTarget, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT x.project_id::text, x.workspace_id::text, x.repo, x.base,
		        COALESCE((SELECT array_agg(pc.sha256 ORDER BY pc.sha256) FROM preview_configs pc
		                  WHERE pc.project_id = x.project_id AND pc.approved_at IS NOT NULL), '{}')
		 FROM (
		   SELECT DISTINCT ON (t.project_id) t.project_id, t.workspace_id, t.repo, t.created_at, rp.default_branch AS base
		   FROM tasks t
		   JOIN workspaces w ON w.id = t.workspace_id
		   JOIN repos rp ON rp.project_id = t.project_id AND lower(rp.full_name) = t.repo
		   WHERE t.runner_id = $1 AND t.kind = 'task' AND t.agent <> '' AND t.project_id IS NOT NULL
		     AND t.created_at > now() - $3::interval AND rp.default_branch <> ''
		     AND `+claimWorkspaces("$2")+`
		   ORDER BY t.project_id, t.created_at DESC
		 ) x
		 ORDER BY x.created_at DESC LIMIT $4`,
		c.ID, nilIfEmpty(c.WorkspaceID), poolWindow.String(), runnerapi.MaxPoolTargets)
	if err != nil {
		return nil, fmt.Errorf("tasks: pool targets: %w", err)
	}
	type target struct {
		t           runnerapi.PoolTarget
		workspaceID string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (target, error) {
		var x target
		return x, r.Scan(&x.t.Project, &x.workspaceID, &x.t.Repo, &x.t.BaseBranch, &x.t.ApprovedConfigs)
	})
	if err != nil {
		return nil, fmt.Errorf("tasks: scan pool targets: %w", err)
	}
	out := make([]runnerapi.PoolTarget, 0, len(list))
	for _, x := range list {
		layers, _, _, err := s.templateLayers(ctx, x.workspaceID, x.t.Project, "")
		if err != nil {
			return nil, err
		}
		settings, _, err := plan.Merge(s.opts.Instance, layers...)
		var fe *plan.FieldError
		if errors.As(err, &fe) {
			// A default template that no longer passes makes no workspace;
			// the project's tasks get the same 422.
			slog.Warn("tasks: pool target settings", "project", x.t.Project, "error", err)
			continue
		}
		if err != nil {
			return nil, err
		}
		x.t.Settings = settings
		out = append(out, x.t)
	}
	return out, nil
}

// PreviewCache is GET /api/projects/{slug}/preview-cache: what the
// workspace's runners keep to start the project's tasks fast.
type PreviewCache struct {
	Images []CacheImage     `json:"images"`
	Pool   []CacheWorkspace `json:"pool"`
}

// CacheRunner names the runner of a cache item.
type CacheRunner struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CacheImage is one project image on a runner.
type CacheImage struct {
	Runner     CacheRunner `json:"runner"`
	Key        string      `json:"key"`
	BuiltAt    time.Time   `json:"built_at"`
	SizeMiB    int         `json:"size_mib"`
	Rebuilding bool        `json:"rebuilding"`
}

// CacheWorkspace is one waiting workspace on a runner.
type CacheWorkspace struct {
	Runner CacheRunner `json:"runner"`
	Commit string      `json:"commit"`
	Ready  bool        `json:"ready"`
}

// maxCacheRunners bounds the runners PreviewCache reads.
//
// ponytail: the 100 newest runners the workspace may use; a workspace with
// more sees only theirs. Page it if one ever has that many.
const maxCacheRunners = 100

// PreviewCache reads the cache reports of the runners the workspace may
// use, keeping the project's items.
func (s *Service) PreviewCache(ctx context.Context, cur workspaces.Current, userID, slug string) (PreviewCache, error) {
	out := PreviewCache{Images: []CacheImage{}, Pool: []CacheWorkspace{}}
	p, err := s.projects.Get(ctx, cur.ID, userID, slug)
	if errors.Is(err, projects.ErrNotFound) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, fmt.Errorf("tasks: project: %w", err)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT r.id::text, r.name, r.cache FROM runners r WHERE `+usableRunner+` ORDER BY r.created_at DESC, r.id LIMIT $2`,
		cur.ID, maxCacheRunners)
	if err != nil {
		return out, fmt.Errorf("tasks: preview cache: %w", err)
	}
	var rn CacheRunner
	var cache runnerapi.CacheReport
	if _, err := pgx.ForEachRow(rows, []any{&rn.ID, &rn.Name, &cache}, func() error {
		for _, i := range cache.Images {
			if i.Project == p.ID {
				out.Images = append(out.Images, CacheImage{Runner: rn, Key: i.Key, BuiltAt: i.BuiltAt, SizeMiB: i.SizeMiB, Rebuilding: i.Rebuilding})
			}
		}
		for _, w := range cache.Pool {
			if w.Project == p.ID {
				out.Pool = append(out.Pool, CacheWorkspace{Runner: rn, Commit: w.Commit, Ready: w.Ready})
			}
		}
		cache = runnerapi.CacheReport{}
		return nil
	}); err != nil {
		return out, fmt.Errorf("tasks: scan preview cache: %w", err)
	}
	return out, nil
}

func (s *Service) handlePreviewCache(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	if !manifest.ValidSlug(slug) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	c, err := s.PreviewCache(r.Context(), cur, uid(r), slug)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, c)
}
