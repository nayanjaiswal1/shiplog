package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/nayanjaiswal1/kit/db"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// Milestone 5: pushes and pull requests of a task's work (contracts m5
// §3.2, §5.2-5.4, §6).

var (
	errPRExists      = errors.New("tasks: task has a pull request")
	errPushActive    = errors.New("tasks: push active")
	errNothingToPush = errors.New("tasks: nothing to push")
	errTaskClosed    = errors.New("tasks: task closed")
	errNoAgentWork   = errors.New("tasks: task has no agent")
	errUnpushed      = errors.New("tasks: unpushed work")
)

// Sentences of the git host's errors, shared by the user API, the runner
// API and the push's reason 'pr'.
const (
	noAppMessage = "Pushing needs the shiplog GitHub App installed on this workspace's GitHub account. " +
		"Install it in Settings → Workspace."
	permissionMessage = "The shiplog GitHub App needs write access to Contents and Pull requests. " +
		"An owner of the GitHub account must approve the new permissions in GitHub → Settings → Applications → shiplog."
)

// unpushed is the SQL condition "task t has work never pushed" (contracts
// m5 §2).
const unpushed = `(t.kind = 'task' AND t.agent <> '' AND t.changes <> '[]'::jsonb AND t.work_head <> t.pushed_work_head)`

// Bounds of a PR's title and body (gitprovider.PRInput) and the drafted body.
const (
	maxPRTitle      = 256
	maxPRBody       = 65536
	maxDraftMessage = 60000
)

// Push is a push request as the dashboard shows it.
type Push struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	Branch    string    `json:"branch"`
	OpenPR    bool      `json:"open_pr"`
	Reason    string    `json:"reason"`
	Detail    string    `json:"detail"`
	HeadSHA   string    `json:"head_sha"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const pushCols = `id, status, branch, open_pr, reason, detail, head_sha, created_at, updated_at`

func scanPush(row pgx.Row) (Push, error) {
	var p Push
	err := row.Scan(&p.ID, &p.Status, &p.Branch, &p.OpenPR, &p.Reason, &p.Detail, &p.HeadSHA, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

// latestPush returns the task's newest push request, nil when none.
func latestPush(ctx context.Context, q querier, taskID string) (*Push, error) {
	p, err := scanPush(q.QueryRow(ctx, `SELECT `+pushCols+` FROM task_pushes WHERE task_id = $1 ORDER BY id DESC LIMIT 1`, taskID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("tasks: latest push: %w", err)
	}
	return &p, nil
}

// provider is the workspace's git host; gitprovider.ErrNoApp when none.
func (s *Service) provider(ctx context.Context, workspaceID string) (gitprovider.Provider, error) {
	if s.opts.Git == nil {
		return nil, fmt.Errorf("tasks: no git provider configured: %w", gitprovider.ErrNoApp)
	}
	p, err := s.opts.Git(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("tasks: git provider: %w", err)
	}
	return p, nil
}

// pushTask is what the push routes read of a visible task.
type pushTask struct {
	workspaceID, kind, agent, desired, state string
	createdBy                                *string
	number                                   int64
	title, ref, repo, branch, pushedSHA      string
	prNumber                                 *int
	hasChanges, unpushed, pushActive         bool
}

// loadPushTask reads a task the caller may see; with lock it locks the row.
func loadPushTask(ctx context.Context, q querier, cur workspaces.Current, userID, id string, lock bool) (pushTask, error) {
	var t pushTask
	forUpdate := ""
	if lock {
		forUpdate = " FOR UPDATE OF t"
	}
	err := q.QueryRow(ctx,
		`SELECT t.workspace_id::text, t.kind, t.agent, t.desired, t.state, t.created_by::text, t.number, t.title, t.ref, t.repo,
		        t.branch, t.pushed_sha, t.pr_number, t.changes <> '[]'::jsonb, `+unpushed+`,
		        EXISTS (SELECT 1 FROM task_pushes x WHERE x.task_id = t.id AND x.status IN ('queued', 'running'))
		 FROM tasks t LEFT JOIN projects p ON p.id = t.project_id
		 WHERE `+visibleTask+` AND t.id = $4`+forUpdate,
		cur.ID, userID, cur.CanManage(), id,
	).Scan(&t.workspaceID, &t.kind, &t.agent, &t.desired, &t.state, &t.createdBy, &t.number, &t.title, &t.ref, &t.repo,
		&t.branch, &t.pushedSHA, &t.prNumber, &t.hasChanges, &t.unpushed, &t.pushActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, fmt.Errorf("tasks: load task for push: %w", err)
	}
	return t, nil
}

// defaultBranch is "task/<number>-<slug>": the title lower-cased, runs of
// other characters than a-z and 0-9 as "-", trimmed, at most 40 characters.
func defaultBranch(number int64, title string) string {
	var b strings.Builder
	dash := false
	for _, c := range strings.ToLower(title) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(c)
			dash = false
			continue
		}
		dash = true
	}
	slug := b.String()
	if len(slug) > 40 {
		slug = strings.TrimRight(slug[:40], "-")
	}
	if slug == "" {
		return "task/" + strconv.FormatInt(number, 10)
	}
	return "task/" + strconv.FormatInt(number, 10) + "-" + slug
}

// PRDraft is GET /api/tasks/{id}/pull-request/draft.
type PRDraft struct {
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

// Draft returns the defaults of the Create PR dialog: the task's branch,
// its ref as base, its title and the agent's last reply with a link back.
//
// ponytail: the agent's last reply stands in for a drafted description; ask
// the agent for one in a dedicated turn if replies prove a poor fit.
func (s *Service) Draft(ctx context.Context, cur workspaces.Current, userID, id string) (PRDraft, error) {
	t, err := loadPushTask(ctx, s.pool, cur, userID, id, false)
	if err != nil {
		return PRDraft{}, err
	}
	if t.agent == "" {
		return PRDraft{}, errNoAgentWork
	}
	var text string
	err = s.pool.QueryRow(ctx,
		`SELECT COALESCE(e.body->>'text', '') FROM task_agent_events e
		 WHERE e.task_id = $1 AND e.kind = $2 AND e.message_id =
		   (SELECT m.id FROM task_messages m WHERE m.task_id = $1 AND m.status = 'done' ORDER BY m.id DESC LIMIT 1)
		 ORDER BY e.idx DESC LIMIT 1`, id, coding.KindMessage).Scan(&text)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return PRDraft{}, fmt.Errorf("tasks: last reply: %w", err)
	}
	footer := "---\nshiplog task #" + strconv.FormatInt(t.number, 10) + ": " + s.taskURL(id)
	body := footer
	if text = strings.TrimSpace(cutBytes(text, maxDraftMessage)); text != "" {
		body = text + "\n\n" + footer
	}
	branch := t.branch
	if branch == "" {
		branch = defaultBranch(t.number, t.title)
	}
	return PRDraft{Branch: branch, Base: t.ref, Title: truncate(t.title, maxPRTitle), Body: body}, nil
}

// taskURL is the task's dashboard page.
func (s *Service) taskURL(id string) string { return s.opts.PublicURL + "/tasks/" + id }

// PushInput is a validated push or pull-request request.
type PushInput struct {
	OpenPR bool
	Branch string // "" = the task's branch or the default
	Title  string // with OpenPR
	Body   string
	Draft  bool
}

// RequestPush queues a push of the task's work (and with in.OpenPR a pull
// request after it) for the task's runner (contracts m5 §3.2 step 1).
func (s *Service) RequestPush(ctx context.Context, cur workspaces.Current, userID, id string, in PushInput) (Push, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Push{}, fmt.Errorf("tasks: begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if err := lockGenerations(ctx, tx); err != nil {
		return Push{}, err
	}
	t, err := loadPushTask(ctx, tx, cur, userID, id, true)
	if err != nil {
		return Push{}, err
	}
	switch {
	case t.agent == "":
		return Push{}, errNoAgentWork
	case !canMessage(cur, userID, t.kind, t.createdBy):
		return Push{}, ErrForbidden
	case t.desired != runnerapi.DesiredRunning || t.state == runnerapi.StateClosed:
		return Push{}, errTaskClosed
	case in.OpenPR && t.prNumber != nil:
		return Push{}, errPRExists
	case t.pushActive:
		return Push{}, errPushActive
	// A PR whose opening failed after its push is asked for again with
	// nothing new to push: the push is a no-op fast-forward.
	case in.OpenPR && !t.hasChanges, !in.OpenPR && !t.unpushed:
		return Push{}, errNothingToPush
	}
	branch := in.Branch
	if branch == "" {
		branch = t.branch
	}
	if branch == "" {
		branch = defaultBranch(t.number, t.title)
	}
	// The work goes to a branch of its own, never straight onto the PR's base
	// (security §4); the push Job also refuses a first push to any branch
	// that already exists (PushRequest.NewBranch).
	if strings.TrimPrefix(branch, "refs/heads/") == strings.TrimPrefix(t.ref, "refs/heads/") {
		return Push{}, fieldError("branch", "Push to a new branch, not the base branch "+t.ref+".")
	}
	if t.pushedSHA != "" && t.branch != "" && branch != t.branch {
		return Push{}, fieldError("branch", "The branch is fixed after the first push: "+t.branch+".")
	}
	if _, err := s.provider(ctx, t.workspaceID); err != nil {
		return Push{}, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tasks SET branch = $2, generation = nextval('task_generation_seq'), updated_at = now() WHERE id = $1`,
		id, branch); err != nil {
		if db.IsUniqueViolation(err) {
			return Push{}, fieldError("branch", "Another open task of this repo pushes to this branch.")
		}
		return Push{}, fmt.Errorf("tasks: set branch: %w", err)
	}
	var title, body string
	if in.OpenPR {
		title, body = in.Title, in.Body
	}
	p, err := scanPush(tx.QueryRow(ctx,
		`INSERT INTO task_pushes (task_id, requested_by, branch, open_pr, pr_title, pr_body, pr_draft)
		 VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+pushCols,
		id, userID, branch, in.OpenPR, title, body, in.OpenPR && in.Draft))
	if err != nil {
		return Push{}, fmt.Errorf("tasks: insert push: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Push{}, fmt.Errorf("tasks: commit push: %w", err)
	}
	return p, nil
}

// TaskChanges is GET /api/tasks/{id}/changes.
type TaskChanges struct {
	Head       string                 `json:"head"`
	PushedHead string                 `json:"pushed_head"`
	PushedSHA  string                 `json:"pushed_sha"`
	Changes    []runnerapi.FileChange `json:"changes"`
	Truncated  bool                   `json:"truncated"`
	Unpushed   bool                   `json:"unpushed"`
}

// Changes returns the files the task's agent changed, as the runner last
// reported them.
func (s *Service) Changes(ctx context.Context, cur workspaces.Current, userID, id string) (TaskChanges, error) {
	var c TaskChanges
	err := s.pool.QueryRow(ctx,
		`SELECT t.work_head, t.pushed_work_head, t.pushed_sha, t.changes, t.changes_truncated, `+unpushed+`
		 FROM tasks t LEFT JOIN projects p ON p.id = t.project_id
		 WHERE `+visibleTask+` AND t.id = $4`,
		cur.ID, userID, cur.CanManage(), id).Scan(&c.Head, &c.PushedHead, &c.PushedSHA, &c.Changes, &c.Truncated, &c.Unpushed)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, fmt.Errorf("tasks: changes: %w", err)
	}
	if c.Changes == nil {
		c.Changes = []runnerapi.FileChange{}
	}
	return c, nil
}

// Runner side.

// errPushNotRunning: a token is minted only for a running push.
var errPushNotRunning = errConflict{"a push token is given only for a running push of a running task"}

// PushToken mints the token the push Job uses (contracts m5 §5.2). It is
// never logged or stored.
func (s *Service) PushToken(ctx context.Context, c caller, taskID string, pushID int64) (runnerapi.PushToken, error) {
	var workspaceID, repo, desired, state, status string
	err := s.pool.QueryRow(ctx,
		`SELECT t.workspace_id::text, t.repo, t.desired, t.state, p.status
		 FROM tasks t JOIN task_pushes p ON p.task_id = t.id AND p.id = $3
		 WHERE t.id = $1 AND t.runner_id = $2`, taskID, c.ID, pushID).Scan(&workspaceID, &repo, &desired, &state, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return runnerapi.PushToken{}, ErrNotFound
	}
	if err != nil {
		return runnerapi.PushToken{}, fmt.Errorf("tasks: load push: %w", err)
	}
	if status != runnerapi.PushRunning || desired != runnerapi.DesiredRunning || state == runnerapi.StateClosed {
		return runnerapi.PushToken{}, errPushNotRunning
	}
	prov, err := s.provider(ctx, workspaceID)
	if err != nil {
		return runnerapi.PushToken{}, err
	}
	tok, err := prov.PushToken(ctx, repo)
	if err != nil {
		return runnerapi.PushToken{}, fmt.Errorf("tasks: push token: %w", err)
	}
	return runnerapi.PushToken{Token: tok.Token, ExpiresAt: tok.ExpiresAt, Username: tok.Username, Remote: tok.Remote,
		RevokeURL: tok.RevokeURL}, nil
}

// ReportPush moves a push on (contracts m5 §5.4). On done it records what
// was pushed and, when asked and the task has none, opens the PR (§3.2 step
// 7); until then the push stays running, so a repeated done report (after a
// crash) opens it again, idempotently.
func (s *Service) ReportPush(ctx context.Context, c caller, taskID string, pushID int64, rep runnerapi.PushReport) error {
	if !runnerapi.ValidPushReport(rep) {
		return badReport("a push report needs status running, done (with head and work_head) or failed (with a known reason)")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("tasks: begin push report: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	var status, workspaceID string
	var openPR, hasPR bool
	in := gitprovider.PRInput{}
	err = tx.QueryRow(ctx,
		`SELECT p.status, p.open_pr, p.pr_title, p.pr_body, p.pr_draft, p.branch, t.workspace_id::text, t.repo, t.ref,
		        t.pr_number IS NOT NULL
		 FROM task_pushes p JOIN tasks t ON t.id = p.task_id
		 WHERE p.id = $3 AND t.id = $1 AND t.runner_id = $2 FOR UPDATE OF p, t`, taskID, c.ID, pushID,
	).Scan(&status, &openPR, &in.Title, &in.Body, &in.Draft, &in.Head, &workspaceID, &in.Repo, &in.Base, &hasPR)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("tasks: load push for report: %w", err)
	}
	if status == runnerapi.PushDone || status == runnerapi.PushFailed {
		return nil // ended already
	}
	needPR := false
	switch rep.Status {
	case runnerapi.PushRunning:
		_, err = tx.Exec(ctx, `UPDATE task_pushes SET status = 'running', updated_at = now() WHERE id = $1 AND status = 'queued'`, pushID)
	case runnerapi.PushFailed:
		_, err = tx.Exec(ctx,
			`UPDATE task_pushes SET status = 'failed', reason = $2, detail = $3, updated_at = now() WHERE id = $1`,
			pushID, rep.Reason, cutBytes(strings.ToValidUTF8(rep.Detail, "?"), maxDetail))
	case runnerapi.PushDone:
		if _, err := tx.Exec(ctx,
			`UPDATE tasks SET pushed_sha = $2, pushed_work_head = $3, updated_at = now() WHERE id = $1`,
			taskID, rep.Head, rep.WorkHead); err != nil {
			return fmt.Errorf("tasks: record push: %w", err)
		}
		needPR = openPR && !hasPR
		next := runnerapi.PushDone
		if needPR {
			next = runnerapi.PushRunning
		}
		_, err = tx.Exec(ctx, `UPDATE task_pushes SET status = $2, head_sha = $3, updated_at = now() WHERE id = $1`,
			pushID, next, rep.Head)
	}
	if err != nil {
		return fmt.Errorf("tasks: update push: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit push report: %w", err)
	}
	if !needPR {
		return nil
	}
	return s.openPR(ctx, taskID, pushID, workspaceID, in)
}

// openPR opens the pull request of a pushed task and ends its push: done
// with the PR stored, or failed with reason 'pr' and the error's sentence.
func (s *Service) openPR(ctx context.Context, taskID string, pushID int64, workspaceID string, in gitprovider.PRInput) error {
	var pr gitprovider.PR
	prov, err := s.provider(ctx, workspaceID)
	if err == nil {
		pr, err = prov.OpenPR(ctx, in)
	}
	tx, terr := s.pool.Begin(ctx)
	if terr != nil {
		return fmt.Errorf("tasks: begin open pr: %w", terr)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	var status string
	if terr := tx.QueryRow(ctx, `SELECT status FROM task_pushes WHERE id = $1 FOR UPDATE`, pushID).Scan(&status); terr != nil {
		return fmt.Errorf("tasks: lock push: %w", terr)
	}
	if status != runnerapi.PushRunning {
		return nil // another report finished it
	}
	if err == nil {
		sp, serr := tx.Begin(ctx) // a savepoint: a PR another task owns must not abort the transaction
		if serr != nil {
			return fmt.Errorf("tasks: savepoint: %w", serr)
		}
		tag, uerr := sp.Exec(ctx,
			`UPDATE tasks SET pr_number = $2, pr_url = $3, pr_state = $4, pr_head_sha = $5, updated_at = now()
			 WHERE id = $1 AND pr_number IS NULL`, taskID, pr.Number, pr.URL, pr.State, pr.HeadSHA)
		if uerr == nil {
			uerr = sp.Commit(ctx)
		} else if rerr := sp.Rollback(ctx); rerr != nil {
			return fmt.Errorf("tasks: rollback savepoint: %w", rerr)
		}
		switch {
		case db.IsUniqueViolation(uerr):
			err = fmt.Errorf("tasks: pull request #%d belongs to another task", pr.Number)
		case uerr != nil:
			return fmt.Errorf("tasks: store pr: %w", uerr)
		case tag.RowsAffected() > 0:
			if err := enqueueComment(ctx, tx, taskID); err != nil {
				return err
			}
		}
	}
	if err != nil {
		if _, uerr := tx.Exec(ctx,
			`UPDATE task_pushes SET status = 'failed', reason = 'pr', detail = $2, updated_at = now() WHERE id = $1`,
			pushID, cutBytes(prFailure(err), maxDetail)); uerr != nil {
			return fmt.Errorf("tasks: fail push: %w", uerr)
		}
	} else if _, uerr := tx.Exec(ctx, `UPDATE task_pushes SET status = 'done', updated_at = now() WHERE id = $1`, pushID); uerr != nil {
		return fmt.Errorf("tasks: end push: %w", uerr)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("tasks: commit open pr: %w", err)
	}
	return nil
}

// prFailure is the sentence a push failed with reason 'pr' shows.
func prFailure(err error) string {
	switch {
	case errors.Is(err, gitprovider.ErrNoApp):
		return noAppMessage
	case errors.Is(err, gitprovider.ErrPermission):
		return permissionMessage
	}
	return "The push worked, but GitHub did not open the pull request: " + err.Error()
}

// maxChangesJSON keeps tasks.changes under its 256 KiB check, with room for
// the spaces jsonb's text form adds.
const maxChangesJSON = 240 << 10

// ReportWork stores the agent workspace's HEAD and changed files (contracts
// m5 §5.3). Only a kind task task with an agent has a workspace.
func (s *Service) ReportWork(ctx context.Context, c caller, taskID string, rep runnerapi.WorkReport) error {
	if !runnerapi.ValidWorkReport(rep) {
		return badReport("a work report needs a 40-hex head and at most %d changes, sorted by path, with valid counts", runnerapi.MaxChanges)
	}
	changes, truncated := rep.Changes, rep.Truncated
	raw, err := json.Marshal(changes)
	for err == nil && len(raw) > maxChangesJSON {
		changes, truncated = changes[:len(changes)*3/4], true
		raw, err = json.Marshal(changes)
	}
	if err != nil {
		return fmt.Errorf("tasks: encode changes: %w", err)
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE tasks SET work_head = $3, changes = $4, changes_truncated = $5, updated_at = now()
		 WHERE id = $1 AND runner_id = $2 AND kind = 'task' AND agent <> ''`, taskID, c.ID, rep.Head, raw, truncated)
	if err != nil {
		return fmt.Errorf("tasks: store work: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// HTTP handlers.

func (s *Service) handleDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	d, err := s.Draft(r.Context(), cur, uid(r), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, d)
}

// prProblems checks a pull-request body, trimming the branch and title.
func prProblems(in *PushInput) map[string]string {
	fields := map[string]string{}
	in.Branch, in.Title = strings.TrimSpace(in.Branch), strings.TrimSpace(in.Title)
	if in.Branch != "" && !runnerapi.ValidBranch(in.Branch) {
		fields["branch"] = "Use letters, digits, '.', '_', '-' and '/', as a valid git branch name (max 200 characters)."
	}
	if n := utf8.RuneCountInString(in.Title); n < 1 || n > maxPRTitle || !utf8.ValidString(in.Title) {
		fields["title"] = fmt.Sprintf("A title of 1 to %d characters is required.", maxPRTitle)
	}
	if len(in.Body) > maxPRBody || !utf8.ValidString(in.Body) || strings.ContainsRune(in.Body, 0) {
		fields["body"] = fmt.Sprintf("Use at most %d bytes of text.", maxPRBody)
	}
	return fields
}

func (s *Service) handlePullRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Branch string `json:"branch"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		Draft  bool   `json:"draft"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	in := PushInput{OpenPR: true, Branch: req.Branch, Title: req.Title, Body: req.Body, Draft: req.Draft}
	if fields := prProblems(&in); len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	s.writePush(w, r, id, in)
}

func (s *Service) handlePush(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	s.writePush(w, r, id, PushInput{})
}

func (s *Service) writePush(w http.ResponseWriter, r *http.Request, id string, in PushInput) {
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	p, err := s.RequestPush(r.Context(), cur, uid(r), id, in)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusAccepted, p)
}

func (s *Service) handleChanges(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	c, err := s.Changes(r.Context(), cur, uid(r), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, c)
}

// pushParam reads {push}, writing 404 when it is not a positive number.
func pushParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	n, err := strconv.ParseInt(chi.URLParam(r, "push"), 10, 64)
	if err != nil || n <= 0 {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return 0, false
	}
	return n, true
}

func (s *Service) handleRunnerPushToken(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	push, ok := pushParam(w, r)
	if !ok {
		return
	}
	tok, err := s.PushToken(r.Context(), runnerFrom(r.Context()), id, push)
	if err != nil {
		writeRunnerErr(w, err)
		return
	}
	writeBare(w, http.StatusOK, tok)
}

func (s *Service) handleRunnerPush(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	push, ok := pushParam(w, r)
	if !ok {
		return
	}
	var rep runnerapi.PushReport
	if !decodeStrict(w, r, &rep) {
		return
	}
	if err := s.ReportPush(r.Context(), runnerFrom(r.Context()), id, push, rep); err != nil {
		writeRunnerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRunnerWork(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var rep runnerapi.WorkReport
	if !decodeStrict(w, r, &rep) {
		return
	}
	if err := s.ReportWork(r.Context(), runnerFrom(r.Context()), id, rep); err != nil {
		writeRunnerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
