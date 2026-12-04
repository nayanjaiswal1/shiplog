package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Limits bound one session's model use.
type Limits struct {
	MaxTurns  int           // model calls per user message
	RunTime   time.Duration // wall time per user message
	MaxTokens int64         // input+output tokens over the session's life
}

// Model is the AI behind live sessions and its limits.
type Model struct {
	Provider Provider // nil: live sessions are off
	Limits   Limits
}

// Session is one user's live browser with its conversation.
type Session struct {
	ID     string
	UserID string

	model Model
	exec  *Executor

	mu         sync.Mutex
	state      string // idle|working|takeover|stopped|error
	lastFrame  string // newest live-view JPEG, for viewers who join later
	conv       Conversation
	history    []Event // chat and status, replayed to a reconnecting viewer
	subs       map[chan Event]struct{}
	cancelRun  context.CancelFunc
	resume     chan struct{} // closed by Resume while in takeover
	tokens     int64
	task       string
	startURL   string
	lastActive time.Time
	closed     bool
}

func newSession(id, userID string, m Model, tab *Tab, eg *Egress, glide time.Duration) *Session {
	s := &Session{ID: id, UserID: userID, model: m, conv: m.Provider.New(), state: "idle", subs: map[chan Event]struct{}{}, lastActive: time.Now()}
	s.exec = &Executor{Tab: tab, Egress: eg, Emit: s.publish, Rec: &Recorder{}, Glide: glide}
	return s
}

// publish fans an event out to viewers. Frames are dropped for slow viewers;
// chat and status are kept so a reconnect sees the conversation.
func (s *Session) publish(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Kind == "frame" {
		s.lastFrame = e.Data
	}
	if e.Kind == "message" || e.Kind == "status" || e.Kind == "url" || e.Kind == "error" {
		if e.Kind == "url" && len(s.history) > 0 && s.history[len(s.history)-1].Kind == "url" {
			s.history[len(s.history)-1] = e
		} else {
			s.history = append(s.history, e)
		}
		if len(s.history) > 300 {
			s.history = s.history[len(s.history)-300:]
		}
	}
	for ch := range s.subs {
		select {
		case ch <- e:
		default: // viewer is behind; it catches up on the next event
		}
	}
}

func (s *Session) setState(st string) {
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
	s.publish(Event{Kind: "status", State: st})
}

// State returns the session's state.
func (s *Session) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Subscribe returns past chat events and a live channel; call the returned
// func to unsubscribe. The screencast runs only while someone watches.
func (s *Session) Subscribe() ([]Event, <-chan Event, func()) {
	ch := make(chan Event, 64)
	s.mu.Lock()
	past := append([]Event{{Kind: "status", State: s.state}}, s.history...)
	if s.lastFrame != "" {
		past = append(past, Event{Kind: "frame", Data: s.lastFrame})
	}
	s.subs[ch] = struct{}{}
	first := len(s.subs) == 1
	s.lastActive = time.Now()
	s.mu.Unlock()
	if first {
		if err := s.exec.Tab.Cast(true, func(f Frame) { s.publish(Event{Kind: "frame", Data: f.JPEG}) }); err != nil {
			slog.Warn("agent: start screencast", "error", err)
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			s.exec.Tab.Refresh(ctx)
		}()
	}
	return past, ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		last := len(s.subs) == 0
		s.lastActive = time.Now()
		s.mu.Unlock()
		if last {
			_ = s.exec.Tab.Cast(false, nil)
		}
	}
}

var (
	ErrBusy       = errors.New("the agent is already working; stop it or wait")
	ErrNotPaused  = errors.New("the agent is not waiting for you")
	ErrBudget     = errors.New("this session used its token budget; start a new session")
	ErrClosed     = errors.New("session closed")
	ErrNotAllowed = errors.New("take over first to control the browser")
)

// Send adds a user message and starts the agent on it.
func (s *Session) Send(text string) error {
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return ErrClosed
	case s.state == "working" || s.state == "takeover":
		s.mu.Unlock()
		return ErrBusy
	case s.model.Limits.MaxTokens > 0 && s.tokens >= s.model.Limits.MaxTokens:
		s.mu.Unlock()
		return ErrBudget
	}
	if s.task == "" {
		s.task = text
	}
	s.conv.AddUser(text)
	ctx, cancel := context.WithTimeout(context.Background(), s.model.Limits.RunTime)
	s.cancelRun = cancel
	s.state = "working"
	s.lastActive = time.Now()
	s.mu.Unlock()
	s.publish(Event{Kind: "message", Role: "user", Text: text})
	s.publish(Event{Kind: "status", State: "working"})
	go s.run(ctx, cancel)
	return nil
}

// Stop cancels the current run. The conversation stays, so a follow-up continues.
func (s *Session) Stop() {
	s.mu.Lock()
	cancel := s.cancelRun
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// TakeOver pauses the agent before its next action and hands the browser to the user.
func (s *Session) TakeOver() {
	s.mu.Lock()
	if s.state == "takeover" || s.closed {
		s.mu.Unlock()
		return
	}
	s.resume = make(chan struct{})
	s.state = "takeover"
	s.mu.Unlock()
	s.publish(Event{Kind: "status", State: "takeover"})
}

// Resume hands control back to the agent.
func (s *Session) Resume() error {
	s.mu.Lock()
	if s.state != "takeover" {
		s.mu.Unlock()
		return ErrNotPaused
	}
	close(s.resume)
	s.resume = nil
	if s.cancelRun != nil {
		s.state = "working"
	} else {
		s.state = "idle"
	}
	st := s.state
	s.mu.Unlock()
	s.publish(Event{Kind: "status", State: st})
	return nil
}

// waitIfPaused blocks while the user has control.
func (s *Session) waitIfPaused(ctx context.Context) error {
	s.mu.Lock()
	ch := s.resume
	s.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// UserControls reports whether the user may drive the browser directly:
// only when the agent is not acting.
func (s *Session) UserControls() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state != "working"
}

func (s *Session) run(ctx context.Context, cancel context.CancelFunc) {
	defer func() {
		cancel()
		s.mu.Lock()
		s.cancelRun = nil
		s.resume = nil
		if s.state != "error" {
			s.state = "idle"
		}
		st := s.state
		s.lastActive = time.Now()
		s.mu.Unlock()
		s.publish(Event{Kind: "status", State: st})
	}()
	if err := s.loop(ctx); err != nil {
		msg := sentence(err)
		switch {
		case errors.Is(err, context.Canceled):
			msg = "Stopped."
		case errors.Is(err, context.DeadlineExceeded):
			msg = "Stopped: this request hit the time limit."
		default:
			slog.Warn("agent: run", "session", s.ID, "error", err)
		}
		s.publish(Event{Kind: "message", Role: "system", Text: msg})
	}
}

// loop runs model turns until the model stops calling tools. Only this
// goroutine touches s.conv while the session is working.
func (s *Session) loop(ctx context.Context) error {
	for turn := 0; turn < s.model.Limits.MaxTurns; turn++ {
		if err := s.waitIfPaused(ctx); err != nil {
			return err
		}
		reply, err := s.conv.Next(ctx)
		s.mu.Lock()
		s.tokens += reply.Tokens
		over := s.model.Limits.MaxTokens > 0 && s.tokens >= s.model.Limits.MaxTokens
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if reply.Text != "" {
			s.publish(Event{Kind: "message", Role: "assistant", Text: reply.Text})
		}
		if len(reply.Calls) == 0 {
			return nil
		}
		s.conv.AddResults(s.runTools(ctx, reply.Calls))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if over {
			return ErrBudget
		}
	}
	return fmt.Errorf("stopped after %d steps; send a message to continue", s.model.Limits.MaxTurns)
}

// runTools executes a turn's calls in order. After a failure the rest are
// skipped, since they were planned on a page state that no longer holds.
// Every call gets a result, even when the run is cancelled.
func (s *Session) runTools(ctx context.Context, calls []ToolCall) []ToolOutput {
	var outs []ToolOutput
	failed := false
	for _, c := range calls {
		o := ToolOutput{Call: c}
		var err error
		switch {
		case failed:
			err = errors.New("Not executed: an earlier action in this turn failed.")
		case ctx.Err() != nil:
			err = errors.New("Not executed: the user stopped the agent.")
		case c.Browser:
			if err = s.waitIfPaused(ctx); err == nil {
				var res Result
				res, err = s.exec.Run(ctx, c.Name, c.Input)
				o.Text, o.Image = res.Text, res.Image
			}
		case c.Name == "request_human_takeover":
			o.Text, err = s.handOver(ctx, c.Input)
		case c.Name == "add_assertion":
			o.Text, err = s.assert(ctx, c.Input)
		default:
			err = fmt.Errorf("unknown tool %s", c.Name)
		}
		if err != nil {
			failed = true
			o.IsError, o.Text, o.Image = true, err.Error(), ""
		}
		if c.Browser && ctx.Err() == nil {
			u, title := s.exec.Tab.URL(ctx)
			o.URL, o.Title = u, clean(title, 200)
		}
		outs = append(outs, o)
	}
	return outs
}

func (s *Session) handOver(ctx context.Context, raw json.RawMessage) (string, error) {
	var in struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(raw, &in)
	reason := clean(in.Reason, 300)
	if reason == "" {
		reason = "this step needs you."
	}
	s.TakeOver()
	s.publish(Event{Kind: "message", Role: "assistant", Text: "Please take over for this step: " + reason + " Press Resume AI when you're done."})
	if err := s.waitIfPaused(ctx); err != nil {
		return "", err
	}
	return "The user finished the step and handed control back. Check the page before continuing.", nil
}

func (s *Session) assert(ctx context.Context, raw json.RawMessage) (string, error) {
	var in struct{ Kind, Text, Role, Name string }
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", err
	}
	st := Step{Text: in.Text, Role: in.Role, Name: in.Name}
	switch in.Kind {
	case "text":
		st.Action = "expect_text"
	case "url":
		st.Action = "expect_url"
	case "element":
		st.Action = "expect_element"
	default:
		return "", errors.New("kind must be text, url or element")
	}
	if err := checkStep(ctx, s.exec.Tab, st); err != nil {
		return "", fmt.Errorf("assertion does not hold: %w", err)
	}
	s.exec.record(st)
	s.publish(Event{Kind: "step", Text: "Check added: " + describeCheck(st)})
	return "Assertion holds and was added to the test.", nil
}

// Recording returns what a saved test needs from this session.
func (s *Session) Recording() (task, startURL string, steps []Step) {
	s.mu.Lock()
	task = s.task
	s.mu.Unlock()
	steps = s.exec.Rec.Steps()
	for _, st := range steps {
		if st.Action == "navigate" {
			startURL = st.URL
			break
		}
	}
	return task, startURL, steps
}

func (s *Session) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancel := s.cancelRun
	if s.resume != nil {
		close(s.resume)
		s.resume = nil
	}
	for ch := range s.subs {
		close(ch)
		delete(s.subs, ch)
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.exec.Tab.Close()
}
