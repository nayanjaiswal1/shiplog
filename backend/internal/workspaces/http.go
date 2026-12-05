package workspaces

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
)

// AppInfo is how the UI reaches the GitHub App; zero when none is configured.
type AppInfo struct {
	WebURL        string // https://github.com, or a GitHub Enterprise origin
	Slug          string
	WebhookSecret string
}

// Handler serves the workspace endpoints.
type Handler struct {
	S   *Service
	App AppInfo
}

var errSpecs = map[error]httputil.ErrSpec{
	ErrNotFound:            {Status: http.StatusNotFound, Message: "Not found."},
	ErrPersonal:            {Status: http.StatusConflict, Message: "Your personal workspace is just for you. Create a team workspace to add people."},
	ErrForbidden:           {Status: http.StatusForbidden, Message: "Your role in this workspace does not allow that."},
	ErrLastOwner:           {Status: http.StatusConflict, Message: "A workspace needs at least one owner. Make someone else an owner first."},
	ErrLimit:               {Status: http.StatusConflict, Message: "This would go over the limit for workspaces or members."},
	ErrAlreadyMember:       {Status: http.StatusConflict, Fields: map[string]string{"login": "They are already a member."}},
	ErrNoGitHubUser:        {Status: http.StatusUnprocessableEntity, Fields: map[string]string{"login": "No GitHub account has this username."}},
	ErrNoApp:               {Status: http.StatusServiceUnavailable, Message: "The GitHub App is not set up on this server."},
	ErrNotInstallAdmin:     {Status: http.StatusForbidden, Code: "not_admin", Message: "Only an admin of the GitHub account the app is installed on can connect it."},
	ErrNeedOrgScope:        {Status: http.StatusForbidden, Code: "need_scope", Message: "shiplog cannot see your organization memberships. Sign out and sign in again to grant access."},
	github.ErrUnauthorized: {Status: http.StatusUnauthorized, Message: "GitHub rejected your token. Sign in again."},
}

var writeErr = httputil.DomainErrorWriter(errSpecs, "Something went wrong. Try again.")

// Routes mounts /api/workspaces (the caller's list) and /api/workspace (the
// active one); the caller wraps them in auth, CSRF and Middleware.
func (h *Handler) Routes(r chi.Router) {
	r.Route("/workspaces", func(r chi.Router) {
		r.Get("/", h.list)
		r.Post("/", h.create)
		r.Post("/link-installation", h.linkInstallation)
		r.Post("/{id}/switch", h.switchTo)
		r.Post("/{id}/accept", h.accept)
		r.Delete("/{id}/invite", h.decline)
	})
	r.Route("/workspace", func(r chi.Router) {
		r.Get("/", h.current)
		r.Post("/invites", h.invite)
		r.Delete("/invites/{githubID}", h.revokeInvite)
		r.Post("/members/{userID}", h.setRole)
		r.Delete("/members/{userID}", h.removeMember)
	})
}

func uid(r *http.Request) string { id, _ := auth.UserID(r.Context()); return id }

// installURL starts the App install ("" when no App is configured). GitHub
// hands state back on the Setup URL: the workspace to link, or none for a new one.
func (h *Handler) installURL(workspaceID string) string {
	if h.App.Slug == "" {
		return ""
	}
	u := h.App.WebURL + "/apps/" + h.App.Slug + "/installations/new"
	if workspaceID != "" {
		u += "?state=" + url.QueryEscape(workspaceID)
	}
	return u
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	cur := FromContext(r.Context())
	items, err := h.S.List(r.Context(), uid(r), cur.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	invites, err := h.S.MyInvites(r.Context(), uid(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items, "invites": invites, "install_url": h.installURL(""),
	})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"name": "Name is required (max 100 characters)."})
		return
	}
	id, err := h.S.Create(r.Context(), uid(r), req.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// workspaceParam reads {id}, writing 404 when it is not a UUID.
func workspaceParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !users.ValidUUID(id) {
		httputil.WriteError(w, http.StatusNotFound, "Workspace not found.")
		return "", false
	}
	return id, true
}

func (h *Handler) switchTo(w http.ResponseWriter, r *http.Request) {
	id, ok := workspaceParam(w, r)
	if !ok {
		return
	}
	if err := h.S.Switch(r.Context(), uid(r), id); err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (h *Handler) accept(w http.ResponseWriter, r *http.Request) {
	id, ok := workspaceParam(w, r)
	if !ok {
		return
	}
	if err := h.S.AcceptInvite(r.Context(), uid(r), id); err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (h *Handler) decline(w http.ResponseWriter, r *http.Request) {
	id, ok := workspaceParam(w, r)
	if !ok {
		return
	}
	if err := h.S.DeclineInvite(r.Context(), uid(r), id); err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]bool{"declined": true})
}

func (h *Handler) linkInstallation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstallationID int64  `json:"installation_id"`
		State          string `json:"state"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	if req.InstallationID <= 0 {
		httputil.WriteError(w, http.StatusUnprocessableEntity, "Missing installation id.")
		return
	}
	if !users.ValidUUID(req.State) {
		req.State = ""
	}
	id, err := h.S.LinkInstallation(r.Context(), uid(r), req.InstallationID, req.State)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (h *Handler) current(w http.ResponseWriter, r *http.Request) {
	cur := FromContext(r.Context())
	ws, err := h.S.Get(r.Context(), uid(r), cur.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	members, err := h.S.Members(r.Context(), cur.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	invites := []Invite{}
	if cur.CanManage() {
		if invites, err = h.S.Invites(r.Context(), cur.ID); err != nil {
			writeErr(w, err)
			return
		}
	}
	installURL := ""
	if cur.CanManage() && !ws.Installed {
		installURL = h.installURL(cur.ID)
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{
		"workspace": ws, "members": members, "invites": invites,
		"can_manage": cur.CanManage(), "install_url": installURL, "max_members": MaxMembers,
	})
}

// GitHub logins: alphanumerics and single hyphens, at most 39 characters.
var loginRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){0,38}$`)

func validRole(role string) bool { return role == RoleAdmin || role == RoleMember }

func (h *Handler) invite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login string `json:"login"`
		Role  string `json:"role"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Login = strings.TrimPrefix(strings.TrimSpace(req.Login), "@")
	fields := map[string]string{}
	if !loginRE.MatchString(req.Login) {
		fields["login"] = "Enter a GitHub username, e.g. octocat."
	}
	if !validRole(req.Role) {
		fields["role"] = "Choose member or admin."
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	inv, err := h.S.InviteMember(r.Context(), FromContext(r.Context()), uid(r), req.Login, req.Role)
	if err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, inv)
}

func (h *Handler) revokeInvite(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "githubID"), 10, 64)
	if err != nil || id <= 0 {
		httputil.WriteError(w, http.StatusNotFound, "Invite not found.")
		return
	}
	if err := h.S.RevokeInvite(r.Context(), FromContext(r.Context()), id); err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func memberParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "userID")
	if !users.ValidUUID(id) {
		httputil.WriteError(w, http.StatusNotFound, "Member not found.")
		return "", false
	}
	return id, true
}

func (h *Handler) setRole(w http.ResponseWriter, r *http.Request) {
	target, ok := memberParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	if !validRole(req.Role) && req.Role != RoleOwner {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"role": "Choose member, admin or owner."})
		return
	}
	if err := h.S.SetRole(r.Context(), FromContext(r.Context()), target, req.Role); err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]string{"role": req.Role})
}

func (h *Handler) removeMember(w http.ResponseWriter, r *http.Request) {
	target, ok := memberParam(w, r)
	if !ok {
		return
	}
	if err := h.S.RemoveMember(r.Context(), FromContext(r.Context()), uid(r), target); err != nil {
		writeErr(w, err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]bool{"removed": true})
}

// HandleWebhook receives GitHub App webhooks. It applies `installation`
// events; other events are acknowledged and dropped until webhook-driven
// sync (#27) consumes them here.
func (h *Handler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httputil.WriteError(w, http.StatusBadRequest, "Could not read the body.")
		return
	}
	if !github.ValidWebhook(h.App.WebhookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		httputil.WriteError(w, http.StatusUnauthorized, "Bad signature.")
		return
	}
	if r.Header.Get("X-GitHub-Event") != "installation" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var ev struct {
		Action       string `json:"action"`
		Installation struct {
			ID int64 `json:"id"`
		} `json:"installation"`
	}
	if err := json.Unmarshal(body, &ev); err != nil || ev.Installation.ID <= 0 {
		httputil.WriteError(w, http.StatusBadRequest, "Malformed installation event.")
		return
	}
	if err := h.S.InstallationEvent(r.Context(), ev.Action, ev.Installation.ID); err != nil {
		slog.Error("workspaces: webhook", "action", ev.Action, "error", err)
		httputil.WriteError(w, http.StatusInternalServerError, "Could not apply the event.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
