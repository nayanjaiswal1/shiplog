package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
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
	github.ErrUnauthorized: {Status: http.StatusUnauthorized, Message: "GitHub rejected your token. Sign in again."},
	github.ErrForbidden:    {Status: http.StatusForbidden, Message: "shiplog cannot read this repo on GitHub."},
}

var writeErr = httputil.DomainErrorWriter(errSpecs, "Something went wrong. Try again.", writeAPIError)

// Routes mounts /tasks, /agent-keys and /runners; the caller wraps them in
// auth, CSRF and workspaces.Middleware.
func (s *Service) Routes(r chi.Router) {
	r.Route("/tasks", func(r chi.Router) {
		r.Get("/", s.handleList)
		r.Post("/", s.handleCreate)
		r.Get("/{id}", s.handleGet)
		r.Delete("/{id}", s.handleDelete)
		r.Post("/{id}/open", s.handleOpen)
		r.Get("/{id}/messages", s.handleListMessages)
		r.Post("/{id}/messages", s.handleSendMessage)
		r.Post("/{id}/stop", s.handleStop)
		r.Get("/{id}/events", s.handleEvents)
	})
	r.Route("/agent-keys", s.agentKeyRoutes)
	r.Route("/runners", func(r chi.Router) {
		r.Get("/", s.handleListRunners)
		r.Post("/", s.handleCreateRunner)
		r.Delete("/{id}", s.handleDeleteRunner)
	})
}

// ProjectRoutes mounts the preview-config approval and the project secrets
// inside /projects, next to the project routes, under the same middleware
// as Routes.
func (s *Service) ProjectRoutes(r chi.Router) {
	r.Post("/{slug}/preview-config/{sha256}/approve", s.handleApprove)
	r.Get("/{slug}/secrets", s.handleListSecrets)
	r.Put("/{slug}/secrets/{name}", s.handlePutSecret)
	r.Delete("/{slug}/secrets/{name}", s.handleDeleteSecret)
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
	cur := workspaces.FromContext(r.Context())
	s.ws.RefreshAccess(r.Context(), cur.ID, uid(r))
	page, err := s.List(r.Context(), cur, uid(r), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": page.Items, "next_cursor": page.NextCursor})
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
}

// validRef is a git branch or tag name: no spaces, control characters or
// the characters git forbids, no "..", not starting with "-" or "/".
func validRef(s string) bool {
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

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	in := CreateInput{
		Project: strings.TrimSpace(req.Project), Repo: strings.TrimSpace(req.Repo), Ref: strings.TrimSpace(req.Ref),
		Title: strings.TrimSpace(req.Title), IdempotencyKey: r.Header.Get("Idempotency-Key"),
	}
	fields := map[string]string{}
	if !manifest.ValidSlug(in.Project) {
		fields["project"] = "Choose a project."
	}
	if !manifest.ValidRepo(in.Repo) {
		fields["repo"] = "Choose a repo as owner/name."
	}
	if !validRef(in.Ref) {
		fields["ref"] = "Enter a branch or tag."
	}
	if utf8.RuneCountInString(in.Title) > 200 || !utf8.ValidString(in.Title) {
		fields["title"] = "Use at most 200 characters."
	}
	if req.Prompt != "" {
		in.Message = &MessageInput{Body: req.Prompt, Model: req.Model, Key: req.Key}
		messageProblems(*in.Message, "prompt", fields)
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	if len(in.IdempotencyKey) > 100 {
		httputil.WriteError(w, http.StatusBadRequest, "Idempotency-Key is longer than 100 characters.")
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
	if err := s.Delete(r.Context(), cur, uid(r), id); err != nil {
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
	page, err := s.ListRunners(r.Context(), workspaces.FromContext(r.Context()).ID, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": page.Items, "next_cursor": page.NextCursor})
}

func (s *Service) handleCreateRunner(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 100 || !utf8.ValidString(req.Name) {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"name": "Name is required (max 100 characters)."})
		return
	}
	rn, token, err := s.CreateRunner(r.Context(), workspaces.FromContext(r.Context()), uid(r), req.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, map[string]any{"runner": rn, "token": token})
}

func (s *Service) handleDeleteRunner(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	if err := s.DeleteRunner(r.Context(), workspaces.FromContext(r.Context()), id); err != nil {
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
	r.Post(runnerapi.PathAgentKey, s.handleRunnerAgentKey)
	r.Post(runnerapi.PathMessage, s.handleRunnerMessage)
	r.Post(runnerapi.PathUsage, s.handleRunnerUsage)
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
