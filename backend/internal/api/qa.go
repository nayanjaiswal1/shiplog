package api

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nayanjaiswal1/shiplog/backend/internal/qa"
	"github.com/nayanjaiswal1/shiplog/backend/internal/users"
	"github.com/nayanjaiswal1/shiplog/backend/pkg/httputil"
)

func (h *Handler) qaRoutes(r chi.Router) {
	r.Get("/", h.qaOverview)
	r.Post("/settings", h.qaSaveSettings)
	r.Post("/generate", h.qaGenerate)
	r.Get("/runs", h.qaRuns)
	r.Post("/runs", h.qaStartRun)
	r.Get("/runs/{runID}", h.qaRun)
	r.Post("/runs/{runID}/cancel", h.qaCancel)
	r.Get("/cases/{caseID}", h.qaCase)
	r.Delete("/cases/{caseID}", h.qaDeleteCase)
	r.Get("/results/{resultID}/screenshot", h.qaScreenshot)
	r.Get("/agent", h.qaChat)
	r.Post("/agent", h.qaChatSend)
	r.Get("/agent/screen", h.qaChatScreen)
	r.Post("/agent/save", h.qaChatSave)
	r.Delete("/agent", h.qaChatClose)
}

// qaJobError writes the reply for an error from starting a job or chat turn.
func qaJobError(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, users.ErrNoAnthropicKey):
		httputil.WriteError(w, http.StatusConflict, "Add your Anthropic API key under Settings → AI testing first.")
	case errors.Is(err, qa.ErrNoSettings):
		httputil.WriteError(w, http.StatusConflict, "Set the URL of the site to test first.")
	case errors.Is(err, qa.ErrRunning):
		httputil.WriteError(w, http.StatusConflict, "A job is already running. Wait for it or stop it.")
	case errors.Is(err, qa.ErrNoCases):
		httputil.WriteError(w, http.StatusConflict, "There is nothing to run.")
	default:
		serverError(w, what, err)
	}
}

// qaReady checks the feature is on; the browser is optional configuration.
func (h *Handler) qaReady(w http.ResponseWriter) bool {
	if !h.QA.Enabled() {
		httputil.WriteError(w, http.StatusServiceUnavailable, "AI testing is not set up on this server.")
		return false
	}
	return true
}

func (h *Handler) qaOverview(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	settings, err := h.QA.Settings(r.Context(), p.ID)
	if err != nil && !errors.Is(err, qa.ErrNotFound) {
		serverError(w, "qa settings", err)
		return
	}
	cases, err := h.QA.Cases(r.Context(), p.ID)
	if err != nil {
		serverError(w, "qa cases", err)
		return
	}
	active, err := h.QA.ActiveRun(r.Context(), p.ID)
	if err != nil {
		serverError(w, "qa active run", err)
		return
	}
	_, keyErr := h.Users.AnthropicKey(r.Context(), uid)
	if keyErr != nil && !errors.Is(keyErr, users.ErrNoAnthropicKey) {
		serverError(w, "qa key", keyErr)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled": h.QA.Enabled(), "has_key": keyErr == nil, "settings": settings,
		"cases": cases, "active_run": active, "max_cases": qa.MaxCases,
	})
}

func (h *Handler) qaSaveSettings(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	var req struct {
		TargetURL     string  `json:"target_url"`
		Notes         string  `json:"notes"`
		LoginUsername string  `json:"login_username"`
		LoginPassword *string `json:"login_password"` // null keeps the stored one, "" removes it
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.TargetURL, req.LoginUsername = strings.TrimSpace(req.TargetURL), strings.TrimSpace(req.LoginUsername)
	fields := map[string]string{}
	if u, err := url.Parse(req.TargetURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(req.TargetURL) > 500 {
		fields["target_url"] = "Enter the full address, starting with https://."
	}
	if len(req.Notes) > 20000 {
		fields["notes"] = "Keep notes under 20,000 characters."
	}
	if len(req.LoginUsername) > 200 {
		fields["login_username"] = "Keep the username under 200 characters."
	}
	if req.LoginPassword != nil && len(*req.LoginPassword) > 200 {
		fields["login_password"] = "Keep the password under 200 characters."
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	st := qa.Settings{TargetURL: req.TargetURL, Notes: req.Notes, LoginUsername: req.LoginUsername}
	if err := h.QA.SaveSettings(r.Context(), p.ID, st, req.LoginPassword); err != nil {
		serverError(w, "qa save settings", err)
		return
	}
	saved, err := h.QA.Settings(r.Context(), p.ID)
	if err != nil {
		serverError(w, "qa settings", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, saved)
}

func (h *Handler) qaGenerate(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok || !h.qaReady(w) {
		return
	}
	id, err := h.QA.StartGenerate(r.Context(), p, uid)
	if err != nil {
		qaJobError(w, "qa generate", err)
		return
	}
	httputil.WriteJSON(w, http.StatusAccepted, map[string]any{"run_id": id})
}

func (h *Handler) qaStartRun(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok || !h.qaReady(w) {
		return
	}
	var req struct {
		CaseIDs    []string `json:"case_ids"`
		OnlyFailed bool     `json:"only_failed"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.CaseIDs) > qa.MaxCases {
		httputil.WriteError(w, http.StatusBadRequest, "Too many cases.")
		return
	}
	for _, id := range req.CaseIDs {
		if !users.ValidUUID(id) {
			httputil.WriteError(w, http.StatusBadRequest, "Unknown test case.")
			return
		}
	}
	id, err := h.QA.StartRun(r.Context(), p, uid, req.CaseIDs, req.OnlyFailed)
	if err != nil {
		qaJobError(w, "qa start run", err)
		return
	}
	httputil.WriteJSON(w, http.StatusAccepted, map[string]any{"run_id": id})
}

func int64Param(r *http.Request, name string) (int64, bool) {
	n, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	return n, err == nil && n > 0
}

func (h *Handler) qaRuns(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	var before int64
	if c := r.URL.Query().Get("before"); c != "" {
		n, err := strconv.ParseInt(c, 10, 64)
		if err != nil || n <= 0 {
			httputil.WriteError(w, http.StatusBadRequest, "Invalid cursor.")
			return
		}
		before = n
	}
	runs, next, err := h.QA.Runs(r.Context(), p.ID, before)
	if err != nil {
		serverError(w, "qa runs", err)
		return
	}
	var nextCursor *string
	if next > 0 {
		s := strconv.FormatInt(next, 10)
		nextCursor = &s
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": runs, "next_cursor": nextCursor})
}

func (h *Handler) qaRun(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	id, valid := int64Param(r, "runID")
	if !valid {
		httputil.WriteError(w, http.StatusNotFound, "Run not found.")
		return
	}
	run, err := h.QA.Run(r.Context(), p.ID, id)
	if errors.Is(err, qa.ErrNotFound) {
		httputil.WriteError(w, http.StatusNotFound, "Run not found.")
		return
	}
	if err != nil {
		serverError(w, "qa run", err)
		return
	}
	results, err := h.QA.RunResults(r.Context(), run.ID)
	if err != nil {
		serverError(w, "qa run results", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"run": run, "results": results})
}

func (h *Handler) qaCancel(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	id, valid := int64Param(r, "runID")
	if !valid {
		httputil.WriteError(w, http.StatusNotFound, "Run not found.")
		return
	}
	stopped, err := h.QA.Cancel(r.Context(), p.ID, id)
	if err != nil && !errors.Is(err, qa.ErrNotFound) {
		serverError(w, "qa cancel", err)
		return
	}
	if !stopped {
		httputil.WriteError(w, http.StatusConflict, "That job is not running.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"canceled": true})
}

func (h *Handler) qaCase(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "caseID")
	if !users.ValidUUID(id) {
		httputil.WriteError(w, http.StatusNotFound, "Test case not found.")
		return
	}
	c, err := h.QA.Case(r.Context(), p.ID, id)
	if errors.Is(err, qa.ErrNotFound) {
		httputil.WriteError(w, http.StatusNotFound, "Test case not found.")
		return
	}
	if err != nil {
		serverError(w, "qa case", err)
		return
	}
	history, err := h.QA.CaseHistory(r.Context(), c.ID)
	if err != nil {
		serverError(w, "qa case history", err)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"case": c, "history": history})
}

func (h *Handler) qaDeleteCase(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "caseID")
	if !users.ValidUUID(id) {
		httputil.WriteError(w, http.StatusNotFound, "Test case not found.")
		return
	}
	deleted, err := h.QA.DeleteCase(r.Context(), p.ID, id)
	if err != nil {
		serverError(w, "qa delete case", err)
		return
	}
	if !deleted {
		httputil.WriteError(w, http.StatusNotFound, "Test case not found.")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func writeJPEG(w http.ResponseWriter, img []byte) {
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(img)
}

func (h *Handler) qaScreenshot(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.project(w, r)
	if !ok {
		return
	}
	id, valid := int64Param(r, "resultID")
	if !valid {
		httputil.WriteError(w, http.StatusNotFound, "Screenshot not found.")
		return
	}
	img, err := h.QA.Screenshot(r.Context(), p.ID, id)
	if errors.Is(err, qa.ErrNotFound) {
		httputil.WriteError(w, http.StatusNotFound, "Screenshot not found.")
		return
	}
	if err != nil {
		serverError(w, "qa screenshot", err)
		return
	}
	writeJPEG(w, img)
}

func (h *Handler) qaChat(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	httputil.WriteJSON(w, http.StatusOK, h.QA.ChatState(uid, p.ID))
}

func (h *Handler) qaChatSend(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok || !h.qaReady(w) {
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" || len(req.Message) > 4000 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"message": "Write an instruction under 4,000 characters."})
		return
	}
	if err := h.QA.SendChat(r.Context(), p, uid, req.Message); err != nil {
		if errors.Is(err, qa.ErrRunning) {
			httputil.WriteError(w, http.StatusConflict, "The agent is still working. Wait for its reply.")
			return
		}
		qaJobError(w, "qa chat", err)
		return
	}
	httputil.WriteJSON(w, http.StatusAccepted, h.QA.ChatState(uid, p.ID))
}

func (h *Handler) qaChatScreen(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	img, err := h.QA.ChatScreen(uid, p.ID)
	if err != nil {
		httputil.WriteError(w, http.StatusNotFound, "No live view yet.")
		return
	}
	writeJPEG(w, img)
}

func (h *Handler) qaChatSave(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	var req struct {
		Title   string `json:"title"`
		Feature string `json:"feature"`
	}
	if !httputil.DecodeJSON(w, r, &req) {
		return
	}
	req.Title, req.Feature = strings.TrimSpace(req.Title), strings.TrimSpace(req.Feature)
	fields := map[string]string{}
	if req.Title == "" || len(req.Title) > 200 {
		fields["title"] = "Name the test, under 200 characters."
	}
	if req.Feature == "" || len(req.Feature) > 60 {
		fields["feature"] = "Name the feature, under 60 characters."
	}
	if len(fields) > 0 {
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, fields)
		return
	}
	c, err := h.QA.SaveChat(r.Context(), uid, p.ID, req.Feature, req.Title)
	switch {
	case errors.Is(err, qa.ErrNoSession), errors.Is(err, qa.ErrNoCases):
		httputil.WriteError(w, http.StatusConflict, "Nothing to save yet. Ask the agent to walk through a flow first.")
	case errors.Is(err, qa.ErrRunning):
		httputil.WriteError(w, http.StatusConflict, "Wait for the agent to finish, then save.")
	case errors.Is(err, qa.ErrDuplicate):
		httputil.WriteFieldErrors(w, http.StatusUnprocessableEntity, map[string]string{"title": "A test with this title already exists."})
	case err != nil:
		serverError(w, "qa chat save", err)
	default:
		httputil.WriteJSON(w, http.StatusCreated, c)
	}
}

func (h *Handler) qaChatClose(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.project(w, r)
	if !ok {
		return
	}
	h.QA.CloseChat(uid, p.ID)
	httputil.WriteJSON(w, http.StatusOK, h.QA.ChatState(uid, p.ID))
}
