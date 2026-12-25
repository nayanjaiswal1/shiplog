// Package api holds shiplog's HTTP handlers for projects, sync and compare.
package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/ghsync"
	"github.com/nayanjaiswal1/shiplog/backend/internal/manifest"
	"github.com/nayanjaiswal1/shiplog/backend/internal/projects"
	"github.com/nayanjaiswal1/shiplog/backend/internal/qa"
	"github.com/nayanjaiswal1/shiplog/backend/internal/releasenotes"
	"github.com/nayanjaiswal1/shiplog/backend/internal/report"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/internal/workspaces"
)

// Handler serves the project endpoints.
type Handler struct {
	Projects   *projects.Store
	Workspaces *workspaces.Service
	Sync       *ghsync.Syncer
	Reports    *report.Reports
	Users      *users.Service
	QA         *qa.Service
	Notes      *releasenotes.Service
}

// Routes mounts the handlers; the caller wraps them in auth, CSRF and
// workspaces.Middleware. Members read and sync the projects they can see;
// owners and admins change projects and repos.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/", h.list)
	r.Post("/", h.create)
	r.Post("/import", h.importManifest)
	r.Route("/{slug}", func(r chi.Router) {
		r.Get("/", h.get)
		r.Post("/repos", h.addRepo)
		r.Delete("/repos/{repoID}", h.removeRepo)
		r.Post("/sync", h.sync)
		r.Get("/compare", h.compare)
		r.Get("/changes", h.changes)
		r.Route("/qa", h.qaRoutes)
		r.Route("/release-notes", h.notesRoutes)
	})
}

func serverError(w http.ResponseWriter, what string, err error) {
	slog.Error("api: "+what, "error", err)
	httputil.WriteError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
}

// canManage writes 403 unless the caller may change projects.
func canManage(w http.ResponseWriter, r *http.Request) bool {
	if workspaces.FromContext(r.Context()).CanManage() {
		return true
	}
	httputil.WriteError(w, http.StatusForbidden, "Only workspace owners and admins can change projects.")
	return false
}

// project loads the {slug} project for the caller, writing 404 if absent or
// not visible to them.
func (h *Handler) project(w http.ResponseWriter, r *http.Request) (projects.Project, string, bool) {
	uid, _ := auth.UserID(r.Context())
	slug := chi.URLParam(r, "slug")
	if !manifest.ValidSlug(slug) {
		httputil.WriteError(w, http.StatusNotFound, "Project not found.")
		return projects.Project{}, uid, false
	}
	ws := workspaces.FromContext(r.Context())
	h.Workspaces.RefreshAccess(r.Context(), ws.ID, uid)
	p, err := h.Projects.Get(r.Context(), ws.ID, uid, slug)
	if errors.Is(err, projects.ErrNotFound) {
		httputil.WriteError(w, http.StatusNotFound, "Project not found.")
		return p, uid, false
	}
	if err != nil {
		serverError(w, "get project", err)
		return p, uid, false
	}
	return p, uid, true
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	uid, _ := auth.UserID(r.Context())
	cursor := r.URL.Query().Get("cursor")
	if cursor != "" && !manifest.ValidSlug(cursor) {
		httputil.WriteError(w, http.StatusBadRequest, "Invalid cursor.")
		return
	}
	ws := workspaces.FromContext(r.Context())
	h.Workspaces.RefreshAccess(r.Context(), ws.ID, uid)
	items, next, err := h.Projects.List(r.Context(), ws.ID, uid, cursor)
	if err != nil {
		serverError(w, "list projects", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	versions, unreleased, err := h.Reports.Versions(r.Context(), p)
	if err != nil {
		serverError(w, "versions", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"project": p, "versions": versions, "unreleased": unreleased})
}

type createRequest struct {
	Slug  string   `json:"slug"`
	Name  string   `json:"name"`
	Repos []string `json:"repos"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if !canManage(w, r) {
		return
	}
	uid, _ := auth.UserID(r.Context())
	var req createRequest
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Slug = strings.TrimSpace(req.Slug)
	req.Name = strings.TrimSpace(req.Name)
	fields := map[string]string{}
	if !manifest.ValidSlug(req.Slug) {
		fields["slug"] = "Use 1-63 lowercase letters, digits and dashes, starting with a letter or digit."
	}
	if req.Name == "" || len(req.Name) > 100 {
		fields["name"] = "Name is required (max 100 characters)."
	}
	if len(req.Repos) > manifest.MaxRepos {
		fields["repos"] = fmt.Sprintf("At most %d repos.", manifest.MaxRepos)
	}
	for i, repo := range req.Repos {
		req.Repos[i] = strings.TrimSpace(repo)
		if !manifest.ValidRepo(req.Repos[i]) {
			fields["repos"] = fmt.Sprintf("%q is not owner/name.", repo)
		}
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	problems, err := h.Workspaces.CheckRepos(r.Context(), workspaces.FromContext(r.Context()), uid, req.Repos)
	if err != nil {
		serverError(w, "check repos", err)
		return
	}
	for repo, msg := range problems {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"repos": repo + ": " + msg})
		return
	}
	err = h.Projects.Save(r.Context(), workspaces.FromContext(r.Context()).ID, manifest.Project{Slug: req.Slug, Name: req.Name, Repos: req.Repos}, false)
	if errors.Is(err, projects.ErrExists) {
		httputil.WriteFieldErrors(w, http.StatusConflict, map[string]string{"slug": "This workspace already has a project with this slug."})
		return
	}
	if err != nil {
		serverError(w, "create project", err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, map[string]string{"slug": req.Slug})
}

// importManifest creates or updates projects from a shiplog.yml body. The
// file is the source of truth: each named project's repo set and settings
// are replaced.
func (h *Handler) importManifest(w http.ResponseWriter, r *http.Request) {
	if !canManage(w, r) {
		return
	}
	uid, _ := auth.UserID(r.Context())
	var req struct {
		YAML string `json:"yaml"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	ps, err := manifest.Parse("shiplog.yml", strings.NewReader(req.YAML))
	if err != nil {
		httputil.WriteError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	var all []string
	for _, p := range ps {
		all = append(all, p.Repos...)
	}
	problems, err := h.Workspaces.CheckRepos(r.Context(), workspaces.FromContext(r.Context()), uid, all)
	if err != nil {
		serverError(w, "check repos", err)
		return
	}
	if len(problems) > 0 {
		var lines []string
		for repo, msg := range problems {
			lines = append(lines, repo+": "+msg)
		}
		httputil.WriteError(w, http.StatusUnprocessableEntity, strings.Join(lines, "\n"))
		return
	}
	slugs := make([]string, 0, len(ps))
	for _, p := range ps {
		if err := h.Projects.Save(r.Context(), workspaces.FromContext(r.Context()).ID, p, true); err != nil {
			serverError(w, "import project", err)
			return
		}
		slugs = append(slugs, p.Slug)
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"slugs": slugs})
}

func (h *Handler) addRepo(w http.ResponseWriter, r *http.Request) {
	if !canManage(w, r) {
		return
	}
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	var req struct {
		Repo string `json:"repo"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Repo = strings.TrimSpace(req.Repo)
	if !manifest.ValidRepo(req.Repo) {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"repo": "Use owner/name, e.g. octocat/hello-world."})
		return
	}
	problems, err := h.Workspaces.CheckRepos(r.Context(), workspaces.FromContext(r.Context()), uid, []string{req.Repo})
	if err != nil {
		serverError(w, "check repo", err)
		return
	}
	if msg, bad := problems[req.Repo]; bad {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"repo": "Repo " + msg + "."})
		return
	}
	switch err := h.Projects.AddRepo(r.Context(), p.ID, req.Repo); {
	case errors.Is(err, projects.ErrRepoExists):
		httputil.WriteFieldErrors(w, http.StatusConflict, map[string]string{"repo": "This repo is already attached."})
	case errors.Is(err, projects.ErrTooManyRepos):
		httputil.WriteFieldErrors(w, http.StatusConflict, map[string]string{"repo": fmt.Sprintf("A project can have at most %d repos.", manifest.MaxRepos)})
	case err != nil:
		serverError(w, "add repo", err)
	default:
		httputil.WriteJSON(w, http.StatusCreated, map[string]string{"repo": req.Repo})
	}
}

func (h *Handler) removeRepo(w http.ResponseWriter, r *http.Request) {
	if !canManage(w, r) {
		return
	}
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "repoID")
	if !users.ValidUUID(id) {
		httputil.WriteError(w, http.StatusNotFound, "Repo not found.")
		return
	}
	removed, err := h.Projects.RemoveRepo(r.Context(), p.ID, id)
	if err != nil {
		serverError(w, "remove repo", err)
		return
	}
	if !removed {
		httputil.WriteError(w, http.StatusNotFound, "Repo not found.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]bool{"removed": true})
}

func (h *Handler) sync(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	if len(p.Repos) == 0 {
		httputil.WriteError(w, http.StatusUnprocessableEntity, "Attach a repo before syncing.")
		return
	}
	id, err := h.Sync.Start(r.Context(), p, uid)
	if errors.Is(err, ghsync.ErrRunning) {
		httputil.WriteError(w, http.StatusConflict, "A sync is already running for this project.")
		return
	}
	if err != nil {
		serverError(w, "start sync", err)
		return
	}
	httputil.WriteJSON(w, http.StatusAccepted, map[string]int64{"run_id": id})
}

func (h *Handler) compare(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	res, err := h.Reports.Compare(r.Context(), p, q.Get("from"), q.Get("to"))
	if errors.Is(err, report.ErrInput) {
		httputil.WriteError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err != nil {
		serverError(w, "compare", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) changes(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	items, next, err := h.Reports.Changes(r.Context(), p, r.URL.Query().Get("cursor"))
	if errors.Is(err, report.ErrInput) {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		serverError(w, "list changes", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}
