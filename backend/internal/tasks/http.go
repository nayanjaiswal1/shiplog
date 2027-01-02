package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/coding"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/plan"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

var errSpecs = map[error]httputil.ErrSpec{
	ErrNotFound:            {Status: http.StatusNotFound, Message: "Not found."},
	ErrForbidden:           {Status: http.StatusForbidden, Message: "Your role in this workspace does not allow that."},
	ErrNoRunner:            {Status: http.StatusConflict, Code: "no_runner", Message: "This workspace has no runner yet. Add one in Settings → Runners."},
	ErrNotReady:            {Status: http.StatusConflict, Message: "The preview is not ready yet."},
	ErrOpenTasks:           {Status: http.StatusConflict, Message: "This runner still has open tasks. Delete them first."},
	ErrNoProject:           {Status: http.StatusUnprocessableEntity, Fields: map[string]string{"project": "No such project."}},
	ErrRepoNotInProject:    {Status: http.StatusUnprocessableEntity, Fields: map[string]string{"repo": "This repo is not part of the project."}},
	ErrNoRef:               {Status: http.StatusUnprocessableEntity, Fields: map[string]string{"ref": "No such branch or tag on GitHub."}},
	ErrTooManySecrets:      {Status: http.StatusConflict, Message: "A project holds at most 100 secrets."},
	ErrQueueFull:           {Status: http.StatusConflict, Code: "queue_full"}, // the message is the error's own (queueFull)
	ErrBackendInUse:        {Status: http.StatusConflict, Code: "backend_in_use", Message: "UI-only tasks still use this backend. Delete them first."},
	ErrTemplateExists:      {Status: http.StatusConflict, Code: "template_exists", Message: "A template with this name already exists here."},
	github.ErrUnauthorized: {Status: http.StatusUnauthorized, Message: "GitHub rejected your token. Sign in again."},
	github.ErrForbidden:    {Status: http.StatusForbidden, Message: "shiplog cannot read this repo on GitHub."},
	// Milestone 5 (contracts m5 §6).
	errPRExists:               {Status: http.StatusConflict, Code: "pr_exists", Message: "This task already has a pull request. Push changes to update it."},
	errPushActive:             {Status: http.StatusConflict, Code: "push_active", Message: "A push of this task is already under way."},
	errNothingToPush:          {Status: http.StatusConflict, Code: "nothing_to_push", Message: "There is nothing new to push."},
	errTaskClosed:             {Status: http.StatusConflict, Code: "task_closed", Message: "The task is closed or being deleted."},
	errNoAgentWork:            {Status: http.StatusConflict, Code: "no_agent", Message: "Only a task with a coding agent has work to push."},
	errUnpushed:               {Status: http.StatusConflict, Code: "unpushed", Message: "This task has work that was never pushed. Push it, or delete it anyway."},
	errNotFork:                {Status: http.StatusConflict, Code: "not_fork", Message: "Only the preview of a fork PR waits for commit approval."},
	errStale:                  {Status: http.StatusConflict, Code: "stale", Message: "This is no longer the PR's latest commit. Reload and approve the new one."},
	gitprovider.ErrNoApp:      {Status: http.StatusConflict, Code: "no_app", Message: noAppMessage},
	gitprovider.ErrPermission: {Status: http.StatusConflict, Code: "app_permissions", Message: permissionMessage},
	// Milestone 6 (contracts m6 §7).
	errAgentBusy: {Status: http.StatusConflict, Code: "agent_busy", Message: "Wait for the agent to finish, or stop it, before switching agent."},
	errNotAsleep: {Status: http.StatusConflict, Code: "not_asleep", Message: "This preview is not asleep."},
}

var writeErr = httputil.DomainErrorWriter(errSpecs, "Something went wrong. Try again.", writeAPIError, writeSettingsError, writeDraftError)

// writeSettingsError answers a setting plan.Merge or plan.ParseLayer
// refused with 422 and the setting's path as the field.
func writeSettingsError(w http.ResponseWriter, err error) bool {
	var fe *plan.FieldError
	if !errors.As(err, &fe) {
		return false
	}
	httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{fe.Field: fe.Message})
	return true
}

// UserMessage is the sentence the HTTP API answers for err, as
// "<field>: <message>" for a field error, for callers outside HTTP (MCP);
// ok is false for an internal error.
func UserMessage(err error) (msg string, ok bool) {
	var ae apiError
	if errors.As(err, &ae) {
		if ae.field != "" {
			return ae.field + ": " + ae.msg, true
		}
		return ae.msg, true
	}
	var fe *plan.FieldError
	if errors.As(err, &fe) {
		return fe.Field + ": " + fe.Message, true
	}
	if errors.Is(err, ErrQueueFull) {
		return err.Error(), true // queueFull carries the person's count
	}
	for target, spec := range errSpecs {
		if !errors.Is(err, target) {
			continue
		}
		for field, m := range spec.Fields {
			return field + ": " + m, true
		}
		return spec.Message, spec.Message != ""
	}
	return "", false
}

// Routes mounts /tasks, /agent-keys and /runners; the caller wraps them in
// auth, CSRF and workspaces.Middleware.
func (s *Service) Routes(r chi.Router) {
	r.Route("/tasks", func(r chi.Router) {
		r.Get("/", s.handleList)
		r.Post("/", s.handleCreate)
		r.Post("/resolve", s.handleResolve)
		r.Get("/compare", s.handleCompare)
		r.Get("/{id}", s.handleGet)
		r.Delete("/{id}", s.handleDelete)
		r.Post("/{id}/open", s.handleOpen)
		r.Get("/{id}/messages", s.handleListMessages)
		r.Post("/{id}/messages", s.handleSendMessage)
		r.Post("/{id}/stop", s.handleStop)
		r.Get("/{id}/events", s.handleEvents)
		r.Get("/{id}/pull-request/draft", s.handleDraft)
		r.Post("/{id}/pull-request", s.handlePullRequest)
		r.Post("/{id}/push", s.handlePush)
		r.Get("/{id}/changes", s.handleChanges)
		r.Post("/{id}/approve-commit", s.handleApproveCommit)
		r.Post("/{id}/keep", s.handleKeep)
	})
	r.Route("/agent-keys", s.agentKeyRoutes)
	r.Route("/task-limits", s.limitRoutes)
	r.Route("/task-templates", s.templateRoutes)
	r.Route("/runners", func(r chi.Router) {
		r.Get("/", s.handleListRunners)
		r.Post("/", s.handleCreateRunner)
		r.Patch("/{id}", s.handleUpdateRunner)
		r.Delete("/{id}", s.handleDeleteRunner)
	})
}

// ProjectRoutes mounts the preview-config approval and draft and the project secrets
// inside /projects, next to the project routes, under the same middleware
// as Routes.
func (s *Service) ProjectRoutes(r chi.Router) {
	r.Post("/{slug}/preview-config/{sha256}/approve", s.handleApprove)
	r.Get("/{slug}/secrets", s.handleListSecrets)
	r.Put("/{slug}/secrets/{name}", s.handlePutSecret)
	r.Delete("/{slug}/secrets/{name}", s.handleDeleteSecret)
	r.Get("/{slug}/pr-previews", s.handleGetPRPreviews)
	r.Put("/{slug}/pr-previews", s.handlePutPRPreviews)
	r.Get("/{slug}/preview-cache", s.handlePreviewCache)
	r.Post("/{slug}/preview-config/draft", s.handleDraftConfig)
	r.Get("/{slug}/preview-config/draft", s.handleGetDraftConfig)
}

// writeDraftError is the writeErr hook for draftError (contracts m7 §3.3):
// {"error": sentence, "code": code}, and "detail" for draft_invalid.
func writeDraftError(w http.ResponseWriter, err error) bool {
	var e draftError
	if !errors.As(err, &e) {
		return false
	}
	body := map[string]any{"error": e.msg, "code": e.code}
	if e.detail != "" {
		body["detail"] = e.detail
	}
	writeBare(w, e.status, body)
	return true
}

func (s *Service) handleDraftConfig(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	if !manifest.ValidSlug(slug) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return
	}
	var req DraftRequest
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Repo, req.Ref, req.Model = strings.TrimSpace(req.Repo), strings.TrimSpace(req.Ref), strings.TrimSpace(req.Model)
	fields := map[string]string{}
	if !manifest.ValidRepo(req.Repo) {
		fields["repo"] = "Choose a repo as owner/name."
	}
	if req.Ref != "" && !ValidRef(req.Ref) {
		fields["ref"] = "Enter a branch or tag."
	}
	if !users.ValidUUID(req.KeyID) {
		fields["key_id"] = "Choose a key."
	}
	if req.Model != "" && !coding.ValidModel(req.Model) {
		fields["model"] = "Use the model's API name."
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	d, err := s.DraftConfig(r.Context(), cur, uid(r), slug, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, d)
}

func (s *Service) handleGetDraftConfig(w http.ResponseWriter, r *http.Request) {
	slug, repo := chi.URLParam(r, "slug"), r.URL.Query().Get("repo")
	if !manifest.ValidSlug(slug) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return
	}
	if !manifest.ValidRepo(repo) {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"repo": "Choose a repo as owner/name."})
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	d, err := s.GetDraft(r.Context(), cur, uid(r), slug, repo)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, d)
}

func uid(r *http.Request) string { id, _ := auth.UserID(r.Context()); return id }

// idParam reads a UUID path parameter, writing 404 otherwise.
func idParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !users.ValidUUID(id) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return "", false
	}
	return strings.ToLower(id), true
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	p, ok := httputil.PageParams(w, r)
	if !ok {
		return
	}
	f, fields := parseListFilter(r.URL.Query())
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	page, err := s.List(r.Context(), cur, uid(r), f, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": page.Items, "next_cursor": page.NextCursor})
}

// parseListFilter reads GET /api/tasks filters; unknown values are field
// errors.
func parseListFilter(q url.Values) (ListFilter, map[string]string) {
	f := ListFilter{Project: q.Get("project"), State: q.Get("state"), Type: q.Get("type"), Agent: q.Get("agent")}
	fields := map[string]string{}
	if f.Project != "" && !manifest.ValidSlug(f.Project) {
		fields["project"] = "Choose a project."
	}
	switch f.State {
	case "", "open", runnerapi.StateQueued, runnerapi.StatePreparing, runnerapi.StateNeedsApproval, runnerapi.StateStarting,
		runnerapi.StateReady, runnerapi.StateAsleep, runnerapi.StateFailed, runnerapi.StateDeleting, runnerapi.StateClosed:
	default:
		fields["state"] = "Choose a task state, or open."
	}
	switch f.Type {
	case "", runnerapi.TypeFull, runnerapi.TypeUI, runnerapi.KindBackend:
	default:
		fields["type"] = "Choose full, ui or backend."
	}
	if f.Agent != "" && f.Agent != "none" && !slices.Contains(plan.Agents, f.Agent) {
		fields["agent"] = "Choose " + strings.Join(plan.Agents, ", ") + " or none."
	}
	return f, fields
}

type createRequest struct {
	Project string `json:"project"`
	Repo    string `json:"repo"`
	Ref     string `json:"ref"`
	Title   string `json:"title"`
	// The first message for the agent (milestone 2); "" = none.
	Prompt string `json:"prompt"`
	Model  string `json:"model"`
	Key    string `json:"key"`
	// The task's own settings layer (milestone 3); absent or null = none.
	Settings json.RawMessage `json:"settings"`
	// The chosen template (milestone 4): "", a template id or
	// "builtin:<slug>".
	Template string `json:"template"`
}

// ValidRef reports whether s is a git branch or tag name: no spaces, control characters or
// the characters git forbids, no "..", not starting with "-" or "/".
func ValidRef(s string) bool {
	if s == "" || len(s) > 255 || strings.Contains(s, "..") || strings.Contains(s, "@{") ||
		strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") ||
		strings.HasSuffix(s, ".lock") || strings.HasSuffix(s, ".") || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if c <= ' ' || c == 0x7f || strings.ContainsRune(`~^:?*[\`, c) || unicode.IsSpace(c) {
			return false
		}
	}
	return true
}

// decodeCreate reads and checks a POST /api/tasks body, or with
// forCreate false a resolve body (project, repo, ref and settings), writing
// the answer on failure.
func (s *Service) decodeCreate(w http.ResponseWriter, r *http.Request, forCreate bool) (CreateInput, bool) {
	var req createRequest
	if !httputil.DecodeJSON(w, r, &req) {
		return CreateInput{}, false
	}
	in := CreateInput{Project: strings.TrimSpace(req.Project), Repo: strings.TrimSpace(req.Repo), Ref: strings.TrimSpace(req.Ref)}
	fields := map[string]string{}
	if !manifest.ValidSlug(in.Project) {
		fields["project"] = "Choose a project."
	}
	if !manifest.ValidRepo(in.Repo) {
		fields["repo"] = "Choose a repo as owner/name."
	}
	if !ValidRef(in.Ref) {
		fields["ref"] = "Enter a branch or tag."
	}
	settings, err := plan.ParseLayer(req.Settings)
	var fe *plan.FieldError
	if errors.As(err, &fe) {
		fields[fe.Field] = fe.Message
	}
	in.Settings, in.Template = settings, strings.TrimSpace(req.Template)
	if forCreate {
		in.Title, in.IdempotencyKey = strings.TrimSpace(req.Title), r.Header.Get("Idempotency-Key")
		if utf8.RuneCountInString(in.Title) > 200 || !utf8.ValidString(in.Title) {
			fields["title"] = "Use at most 200 characters."
		}
		if req.Prompt != "" {
			in.Message = &MessageInput{Body: req.Prompt, Model: req.Model, Key: req.Key}
			messageProblems(*in.Message, "prompt", fields)
		}
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return in, false
	}
	if len(in.IdempotencyKey) > 100 {
		httputil.WriteError(w, http.StatusBadRequest, "Idempotency-Key is longer than 100 characters.")
		return in, false
	}
	return in, true
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	in, ok := s.decodeCreate(w, r, true)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	id, err := s.Create(r.Context(), cur, uid(r), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	d, err := s.Get(r.Context(), cur, uid(r), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, d)
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	d, err := s.Get(r.Context(), cur, uid(r), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, d)
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.Delete(r.Context(), cur, uid(r), id, r.URL.Query().Get("discard") == "true"); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleOpen(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	u, err := s.Open(r.Context(), cur, uid(r), id, time.Now())
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]string{"url": u})
}

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Service) handleApprove(w http.ResponseWriter, r *http.Request) {
	slug, sha := chi.URLParam(r, "slug"), chi.URLParam(r, "sha256")
	if !manifest.ValidSlug(slug) || !sha256RE.MatchString(sha) {
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
		return
	}
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	if err := s.Approve(r.Context(), cur, uid(r), slug, sha); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleListRunners(w http.ResponseWriter, r *http.Request) {
	p, ok := httputil.PageParams(w, r)
	if !ok {
		return
	}
	page, err := s.ListRunners(r.Context(), workspaces.FromContext(r.Context()), uid(r), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, page)
}

// runnerNameProblem checks a runner name, trimming it.
func runnerNameProblem(name *string, fields map[string]string) {
	*name = strings.TrimSpace(*name)
	if *name == "" || utf8.RuneCountInString(*name) > 100 || !utf8.ValidString(*name) {
		fields["name"] = "Name is required (max 100 characters)."
	}
}

func (s *Service) handleCreateRunner(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string   `json:"name"`
		Shared bool     `json:"shared"`
		Labels []string `json:"labels"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	fields := map[string]string{}
	runnerNameProblem(&req.Name, fields)
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	rn, token, err := s.CreateRunner(r.Context(), workspaces.FromContext(r.Context()), uid(r),
		RunnerInput{Name: req.Name, Shared: req.Shared, Labels: req.Labels})
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, map[string]any{"runner": rn, "token": token})
}

func (s *Service) handleUpdateRunner(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Name      *string   `json:"name"`
		Labels    *[]string `json:"labels"`
		Accepting *bool     `json:"accepting"`
	}
	if !decodeStrict(w, r, &req) {
		return
	}
	fields := map[string]string{}
	if req.Name != nil {
		runnerNameProblem(req.Name, fields)
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	rn, err := s.UpdateRunner(r.Context(), workspaces.FromContext(r.Context()), uid(r), id,
		RunnerPatch{Name: req.Name, Labels: req.Labels, Accepting: req.Accepting})
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, rn)
}

func (s *Service) handleDeleteRunner(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	if err := s.DeleteRunner(r.Context(), workspaces.FromContext(r.Context()), uid(r), id); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Runner API. Answers are the bare runnerapi types (no {"data": ...}
// envelope), so both sides decode the same structs; errors are {"error": "..."}.

type runnerKey struct{}

// RunnerRoutes mounts the runner protocol (runnerapi.Path*). The caller adds
// its own rate limit and body limit, outside the session and CSRF group.
func (s *Service) RunnerRoutes(r chi.Router) {
	r.Use(s.requireRunner)
	r.Post(runnerapi.PathPoll, s.handlePoll)
	r.Post(runnerapi.PathState, s.handleState)
	r.Get(runnerapi.PathCode, s.handleCode)
	r.Post(runnerapi.PathSecrets, s.handleRunnerSecrets)
	r.Post(runnerapi.PathRepoTokens, s.handleRunnerRepoTokens)
	r.Post(runnerapi.PathAgentKey, s.handleRunnerAgentKey)
	r.Post(runnerapi.PathMessage, s.handleRunnerMessage)
	r.Post(runnerapi.PathUsage, s.handleRunnerUsage)
	r.Post(runnerapi.PathResources, s.handleRunnerResources)
	r.Post(runnerapi.PathGrow, s.handleRunnerGrow)
	r.Post(runnerapi.PathPushToken, s.handleRunnerPushToken)
	r.Post(runnerapi.PathPush, s.handleRunnerPush)
	r.Post(runnerapi.PathWork, s.handleRunnerWork)
	r.Post(runnerapi.PathCloneToken, s.handleRunnerCloneToken)
}

// requireRunner authenticates "Authorization: Bearer slr_..." (401) and
// then checks the protocol version (426).
func (s *Service) requireRunner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !strings.HasPrefix(token, runnerapi.TokenPrefix) || len(token) > 200 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			httputil.WriteError(w, http.StatusUnauthorized, "Runner token missing or not valid.")
			return
		}
		c, err := s.authenticate(r.Context(), token)
		if errors.Is(err, ErrNotFound) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			httputil.WriteError(w, http.StatusUnauthorized, "Runner token missing or not valid.")
			return
		}
		if err != nil {
			slog.Error("tasks: runner auth", "error", err)
			httputil.WriteError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
			return
		}
		if v := r.Header.Get(runnerapi.VersionHeader); v != runnerapi.Major {
			msg := "runner protocol " + runnerapi.Major + " expected, update the runner"
			if theirs, err := strconv.Atoi(v); err == nil {
				if ours, _ := strconv.Atoi(runnerapi.Major); theirs > ours {
					msg = "runner protocol " + v + " is newer than this server's " + runnerapi.Major + ", update shiplog"
				}
			}
			httputil.WriteError(w, http.StatusUpgradeRequired, msg)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), runnerKey{}, c)))
	})
}

func runnerFrom(ctx context.Context) caller { c, _ := ctx.Value(runnerKey{}).(caller); return c }

func writeBare(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("tasks: write runner response", "error", err)
	}
}

func writeRunnerErr(w http.ResponseWriter, err error) {
	var bad errBadReport
	var conflict errConflict
	switch {
	case errors.As(err, &bad):
		httputil.WriteError(w, http.StatusBadRequest, bad.msg)
	case errors.As(err, &conflict):
		httputil.WriteError(w, http.StatusConflict, conflict.msg)
	case errors.Is(err, ErrNotFound):
		httputil.WriteError(w, http.StatusNotFound, "Not found.")
	case errors.Is(err, gitprovider.ErrNoApp):
		httputil.WriteErrorCode(w, http.StatusConflict, "no_app", noAppMessage)
	case errors.Is(err, gitprovider.ErrPermission):
		httputil.WriteErrorCode(w, http.StatusConflict, "app_permissions", permissionMessage)
	case errors.Is(err, ErrBadClose):
		httputil.WriteError(w, http.StatusConflict, "closed is accepted only when desired is deleted")
	case errors.Is(err, github.ErrNotFound), errors.Is(err, github.ErrForbidden), errors.Is(err, github.ErrUnauthorized),
		errors.Is(err, workspaces.ErrNoInstallation), errors.Is(err, users.ErrNotFound):
		httputil.WriteError(w, http.StatusConflict, "shiplog can no longer read this repo on GitHub")
	default:
		slog.Error("tasks: runner request", "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
	}
}

// decodeStrict decodes a runner's JSON body, refusing unknown fields so a
// protocol mismatch shows at once.
func decodeStrict(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httputil.WriteError(w, http.StatusRequestEntityTooLarge, "Request body is too large.")
			return false
		}
		httputil.WriteError(w, http.StatusBadRequest, "Invalid request body: "+err.Error())
		return false
	}
	return true
}

func (s *Service) handlePoll(w http.ResponseWriter, r *http.Request) {
	var req runnerapi.PollRequest
	if !decodeStrict(w, r, &req) {
		return
	}
	if err := validatePoll(req); err != nil {
		writeRunnerErr(w, err)
		return
	}
	resp, err := s.Poll(r.Context(), runnerFrom(r.Context()), req)
	if err != nil {
		writeRunnerErr(w, err)
		return
	}
	writeBare(w, http.StatusOK, resp)
}

func (s *Service) handleState(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var rep runnerapi.StateReport
	if !decodeStrict(w, r, &rep) {
		return
	}
	if err := s.Report(r.Context(), runnerFrom(r.Context()), id, rep); err != nil {
		writeRunnerErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleCode(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), archiveTimeout)
	defer cancel()
	body, err := s.Code(ctx, runnerFrom(r.Context()), id)
	if err != nil {
		writeRunnerErr(w, err)
		return
	}
	defer body.Close()
	// The server's write timeout is sized for JSON; a large archive needs longer.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(archiveTimeout)); err != nil {
		slog.Warn("tasks: extend write deadline", "error", err)
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, io.LimitReader(body, MaxArchive)); err != nil {
		slog.Warn("tasks: stream code", "task", id, "error", err)
		panic(http.ErrAbortHandler) // cut the stream so the runner sees it incomplete
	}
	if n, _ := io.ReadFull(body, make([]byte, 1)); n > 0 {
		slog.Warn("tasks: code archive over the limit, cut", "task", id, "limit", MaxArchive)
		panic(http.ErrAbortHandler)
	}
}
