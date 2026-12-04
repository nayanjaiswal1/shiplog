package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/nayanjaiswal1/kit/auth"
	"github.com/nayanjaiswal1/kit/httputil"
)

// Handler serves /api/agent. The caller wraps it in auth and CSRF.
type Handler struct {
	M     *Manager
	Store *Store
}

var sessionID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Routes mounts the handlers.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/", h.status)
	r.Post("/sessions", h.create)
	r.Route("/sessions/{sid}", func(r chi.Router) {
		r.Delete("/", h.closeSession)
		r.Get("/events", h.events)
		r.Post("/messages", h.message)
		r.Post("/stop", h.control(func(s *Session) error { s.Stop(); return nil }))
		r.Post("/takeover", h.control(func(s *Session) error { s.TakeOver(); return nil }))
		r.Post("/resume", h.control(func(s *Session) error { return s.Resume() }))
		r.Post("/input", h.input)
		r.Post("/save", h.save)
	})
	r.Get("/tests", h.listTests)
	r.Route("/tests/{tid}", func(r chi.Router) {
		r.Get("/", h.getTest)
		r.Delete("/", h.deleteTest)
		r.Get("/playwright", h.playwright)
		r.Get("/runs", h.runs)
		r.Post("/runs", h.enqueue)
	})
}

func serverError(w http.ResponseWriter, what string, err error) {
	slog.Error("agent: "+what, "error", err)
	httputil.WriteError(w, http.StatusInternalServerError, "Something went wrong. Try again.")
}

func uid(r *http.Request) string { id, _ := auth.UserID(r.Context()); return id }

func (h *Handler) session(w http.ResponseWriter, r *http.Request) (*Session, bool) {
	id := chi.URLParam(r, "sid")
	if !sessionID.MatchString(id) {
		httputil.WriteError(w, http.StatusNotFound, "Session not found.")
		return nil, false
	}
	s, err := h.M.Get(uid(r), id)
	if err != nil {
		httputil.WriteError(w, http.StatusNotFound, "Session not found. It may have closed after being idle.")
		return nil, false
	}
	return s, true
}

func (h *Handler) testID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "tid")
	if _, err := uuid.Parse(id); err != nil {
		httputil.WriteError(w, http.StatusNotFound, "Test not found.")
		return "", false
	}
	return id, true
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"enabled": h.M.HasModel(), "sessions": h.M.List(uid(r))})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	s, err := h.M.Create(uid(r))
	switch {
	case errors.Is(err, ErrNoModel):
		httputil.WriteError(w, http.StatusServiceUnavailable, "The browser agent isn't set up on this server: set SHIPLOG_AGENT_API_KEY (or a local model with SHIPLOG_AGENT_BASE_URL).")
	case errors.Is(err, ErrUserLimit):
		httputil.WriteError(w, http.StatusConflict, "You already have a live browser open. Close it first.")
	case errors.Is(err, ErrCapacity):
		httputil.WriteError(w, http.StatusServiceUnavailable, "All browsers are busy. Try again in a minute.")
	case err != nil:
		serverError(w, "create session", err)
	default:
		httputil.WriteJSON(w, http.StatusCreated, map[string]string{"id": s.ID})
	}
}

func (h *Handler) closeSession(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.session(w, r); !ok {
		return
	}
	_ = h.M.Close(uid(r), chi.URLParam(r, "sid"))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) message(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if !httputil.DecodeJSON(w, r, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" || len([]rune(text)) > 4000 {
		httputil.WriteError(w, http.StatusBadRequest, "Write a message of 1 to 4000 characters.")
		return
	}
	if err := s.Send(text); err != nil {
		httputil.WriteError(w, http.StatusConflict, sentence(err))
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func sentence(err error) string {
	m := err.Error()
	if m == "" {
		return m
	}
	return strings.ToUpper(m[:1]) + m[1:] + "."
}

func (h *Handler) control(fn func(*Session) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, ok := h.session(w, r)
		if !ok {
			return
		}
		if err := fn(s); err != nil {
			httputil.WriteError(w, http.StatusConflict, sentence(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// events streams the live view as server-sent events: past chat first, then
// live events and frames.
func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	// no-transform stops proxies (Next's gzip included) from buffering the stream.
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	past, ch, unsubscribe := s.Subscribe()
	defer unsubscribe()
	write := func(e Event) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		b, err := json.Marshal(e)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	for _, e := range past {
		if !write(e) {
			return
		}
	}
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e, open := <-ch:
			if !open || !write(e) {
				return
			}
		case <-ping.C:
			_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}

// input forwards the user's own mouse and keyboard while they have control.
// It is never recorded into tests: the user may be typing a password.
func (h *Handler) input(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	if !s.UserControls() {
		httputil.WriteError(w, http.StatusConflict, "Press Take over first.")
		return
	}
	var in struct {
		Type string  `json:"type"` // click|move|wheel|key|text|navigate
		X    float64 `json:"x"`
		Y    float64 `json:"y"`
		DX   float64 `json:"dx"`
		DY   float64 `json:"dy"`
		Key  string  `json:"key"`
		Text string  `json:"text"`
		URL  string  `json:"url"`
	}
	if !httputil.DecodeJSON(w, r, &in) {
		return
	}
	if in.X < 0 || in.Y < 0 || in.X >= ViewportW || in.Y >= ViewportH {
		httputil.WriteError(w, http.StatusBadRequest, "Point is outside the page.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	tab := s.exec.Tab
	var err error
	switch in.Type {
	case "click":
		err = tab.Click(ctx, in.X, in.Y, input.MouseButtonLeft, 1, 0)
	case "move":
		err = tab.Mouse(ctx, input.DispatchMouseEventTypeMouseMoved, in.X, in.Y, input.MouseButtonNone, 0, 0)
	case "wheel":
		err = tab.Wheel(ctx, in.X, in.Y, clamp(in.DX, 2000), clamp(in.DY, 2000))
	case "key":
		if len(in.Key) > 40 {
			err = errors.New("key name too long")
			break
		}
		err = tab.Press(ctx, in.Key, 1)
	case "text":
		if len(in.Text) > 2000 {
			err = errors.New("text too long")
			break
		}
		err = tab.InsertText(ctx, in.Text)
	case "navigate":
		var u string
		if u, err = s.exec.Egress.CheckURL(ctx, in.URL); err == nil {
			s.publish(Event{Kind: "url", Text: u})
			err = tab.Navigate(ctx, u)
		}
	default:
		err = errors.New("unknown input type")
	}
	if err != nil {
		httputil.WriteError(w, http.StatusBadRequest, sentence(err))
		return
	}
	if cur, _ := tab.URL(ctx); cur != "" {
		s.publish(Event{Kind: "url", Text: cur})
	}
	tab.Refresh(ctx)
	w.WriteHeader(http.StatusNoContent)
}

func clamp(v, lim float64) float64 { return max(-lim, min(lim, v)) }

func (h *Handler) save(w http.ResponseWriter, r *http.Request) {
	s, ok := h.session(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !httputil.DecodeJSON(w, r, &body) {
		return
	}
	task, start, steps := s.Recording()
	if len(steps) == 0 {
		httputil.WriteError(w, http.StatusBadRequest, "Nothing to save yet: let the agent finish a task first.")
		return
	}
	spec := Spec{Name: strings.TrimSpace(body.Name), Task: task, StartURL: start, Steps: steps}
	if spec.Name == "" {
		spec.Name = clean(task, 200)
	}
	id, err := h.Store.Create(r.Context(), uid(r), spec)
	if err != nil {
		if verr := spec.Validate(); verr != nil {
			httputil.WriteError(w, http.StatusBadRequest, sentence(verr))
			return
		}
		serverError(w, "save test", err)
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, map[string]any{"id": id, "steps": len(steps)})
}

func (h *Handler) listTests(w http.ResponseWriter, r *http.Request) {
	before := r.URL.Query().Get("cursor")
	if before != "" {
		if _, err := uuid.Parse(before); err != nil {
			httputil.WriteError(w, http.StatusBadRequest, "Invalid cursor.")
			return
		}
	}
	items, next, err := h.Store.List(r.Context(), uid(r), before)
	if err != nil {
		serverError(w, "list tests", err)
		return
	}
	if items == nil {
		items = []TestSummary{}
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

func (h *Handler) getTest(w http.ResponseWriter, r *http.Request) {
	id, ok := h.testID(w, r)
	if !ok {
		return
	}
	t, err := h.Store.Get(r.Context(), uid(r), id)
	if h.notFound(w, err, "get test") {
		return
	}
	httputil.WriteJSON(w, http.StatusOK, t)
}

func (h *Handler) notFound(w http.ResponseWriter, err error, what string) bool {
	switch {
	case errors.Is(err, ErrNotFound):
		httputil.WriteError(w, http.StatusNotFound, "Test not found.")
	case err != nil:
		serverError(w, what, err)
	default:
		return false
	}
	return true
}

func (h *Handler) deleteTest(w http.ResponseWriter, r *http.Request) {
	id, ok := h.testID(w, r)
	if !ok {
		return
	}
	if h.notFound(w, h.Store.Delete(r.Context(), uid(r), id), "delete test") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) playwright(w http.ResponseWriter, r *http.Request) {
	id, ok := h.testID(w, r)
	if !ok {
		return
	}
	t, err := h.Store.Get(r.Context(), uid(r), id)
	if h.notFound(w, err, "export test") {
		return
	}
	slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(t.Spec.Name), "-"), "-")
	if slug == "" {
		slug = "test"
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]string{"filename": slug + ".spec.ts", "content": t.Spec.Playwright()})
}

func (h *Handler) runs(w http.ResponseWriter, r *http.Request) {
	id, ok := h.testID(w, r)
	if !ok {
		return
	}
	runs, err := h.Store.Runs(r.Context(), uid(r), id)
	if err != nil {
		serverError(w, "list runs", err)
		return
	}
	if runs == nil {
		runs = []Run{}
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"items": runs})
}

func (h *Handler) enqueue(w http.ResponseWriter, r *http.Request) {
	id, ok := h.testID(w, r)
	if !ok {
		return
	}
	runID, err := h.Store.Enqueue(r.Context(), uid(r), id)
	if errors.Is(err, ErrQueueFull) {
		httputil.WriteError(w, http.StatusTooManyRequests, "You have 20 runs waiting. Wait for some to finish.")
		return
	}
	if h.notFound(w, err, "enqueue run") {
		return
	}
	httputil.WriteJSON(w, http.StatusAccepted, map[string]int64{"id": runID})
}
