package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/releasenotes"
	"github.com/nayanjaiswal1/shiplog/backend/internal/report"
)

// notesRoutes: members read, generate and polish notes; owners and admins
// publish them to GitHub and change the project's settings.
func (h *Handler) notesRoutes(r chi.Router) {
	r.Get("/", h.notesList)
	r.Post("/", h.notesGenerate)
	r.Post("/settings", h.notesSaveSettings)
	r.Post("/{noteID}/publish", h.notesPublish)
	r.Post("/{noteID}/polish", h.notesPolish)
}

// notesRepo picks the repo named by id, or the only repo of p when id is "".
func notesRepo(w http.ResponseWriter, p projects.Project, id string) (projects.Repo, bool) {
	if id == "" && len(p.Repos) == 1 {
		return p.Repos[0], true
	}
	for _, r := range p.Repos {
		if r.ID == id {
			return r, true
		}
	}
	httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"repo_id": "Pick a repo of this project."})
	return projects.Repo{}, false
}

func validTag(w http.ResponseWriter, tag string) bool {
	if core.IsVersionTag(tag) && len(tag) <= 100 {
		return true
	}
	httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"tag": "Pick a version tag such as v1.2.0."})
	return false
}

func (h *Handler) notesList(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	repo, ok := notesRepo(w, p, q.Get("repo"))
	if !ok || !validTag(w, q.Get("tag")) {
		return
	}
	var before int64
	if c := q.Get("cursor"); c != "" {
		n, err := strconv.ParseInt(c, 10, 64)
		if err != nil || n <= 0 {
			httputil.WriteError(w, http.StatusBadRequest, "Invalid cursor.")
			return
		}
		before = n
	}
	items, next, err := h.Notes.List(r.Context(), repo, q.Get("tag"), before)
	if err != nil {
		serverError(w, "list release notes", err)
		return
	}
	settings, err := h.Notes.Settings(r.Context(), p.ID)
	if err != nil {
		serverError(w, "release notes settings", err)
		return
	}
	aiReady, err := h.Notes.CanPolish(r.Context(), uid)
	if err != nil {
		serverError(w, "release notes model", err)
		return
	}
	cursor := ""
	if next > 0 {
		cursor = strconv.FormatInt(next, 10)
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{
		"repo_id": repo.ID, "tag": q.Get("tag"), "items": items, "next_cursor": cursor, "settings": settings, "ai_ready": aiReady,
	})
}

func (h *Handler) notesGenerate(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	var req struct {
		RepoID string `json:"repo_id"`
		Tag    string `json:"tag"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	repo, ok := notesRepo(w, p, req.RepoID)
	if !ok || !validTag(w, req.Tag) {
		return
	}
	n, err := h.Notes.Generate(r.Context(), p, repo, req.Tag, uid)
	if errors.Is(err, report.ErrInput) {
		httputil.WriteError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err != nil {
		serverError(w, "generate release notes", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, n)
}

func (h *Handler) notesSaveSettings(w http.ResponseWriter, r *http.Request) {
	if !canManage(w, r) {
		return
	}
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	var st releasenotes.Settings
	if !httputil.DecodeJSON(w, r, &st) {
		return
	}
	if err := h.Notes.SaveSettings(r.Context(), p.ID, st); err != nil {
		serverError(w, "save release notes settings", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, st)
}

// note loads the {noteID} notes of the {slug} project, writing 404 if absent.
func (h *Handler) note(w http.ResponseWriter, r *http.Request) (projects.Project, releasenotes.Note, string, bool) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return p, releasenotes.Note{}, uid, false
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "noteID"), 10, 64)
	if err != nil || id <= 0 {
		httputil.WriteError(w, http.StatusNotFound, "Release notes not found.")
		return p, releasenotes.Note{}, uid, false
	}
	n, _, err := h.Notes.Get(r.Context(), p, id)
	if errors.Is(err, releasenotes.ErrNotFound) {
		httputil.WriteError(w, http.StatusNotFound, "Release notes not found.")
		return p, n, uid, false
	}
	if err != nil {
		serverError(w, "get release notes", err)
		return p, n, uid, false
	}
	return p, n, uid, true
}

func (h *Handler) notesPublish(w http.ResponseWriter, r *http.Request) {
	if !canManage(w, r) {
		return
	}
	p, n, uid, ok := h.note(w, r)
	if !ok {
		return
	}
	n, err := h.Notes.Publish(r.Context(), p, n, uid)
	switch {
	case err == nil:
		httputil.WriteJSON(w, http.StatusOK, n)
	case n.PublishError != "":
		// Recorded on the notes too. GitHub said no (permission, a person's
		// release), or failed and may work on a retry.
		status := http.StatusBadGateway
		if releasenotes.Permanent(err) {
			status = http.StatusConflict
		}
		httputil.WriteError(w, status, n.PublishError)
	default:
		serverError(w, "publish release notes", err)
	}
}

func (h *Handler) notesPolish(w http.ResponseWriter, r *http.Request) {
	_, n, uid, ok := h.note(w, r)
	if !ok {
		return
	}
	saved, err := h.Notes.Polish(r.Context(), n, uid)
	switch {
	case err == nil:
		httputil.WriteJSON(w, http.StatusOK, saved)
	case errors.Is(err, releasenotes.ErrNoModel):
		httputil.WriteError(w, http.StatusConflict, releasenotes.UserMessage(err, n.Tag))
	case errors.Is(err, releasenotes.ErrModel), errors.Is(err, releasenotes.ErrBadPolish):
		// The model failed or broke the rules: the user can retry.
		slog.Warn("api: polish release notes", "error", err)
		httputil.WriteError(w, http.StatusBadGateway, releasenotes.UserMessage(err, n.Tag))
	default:
		serverError(w, "polish release notes", err)
	}
}
