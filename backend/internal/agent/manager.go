package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Config sizes and secures the agent.
type Config struct {
	ChromePath string
	// NoSandbox starts Chrome without its sandbox, for containers that block
	// user namespaces; the egress proxy remains the network boundary.
	NoSandbox  bool
	AllowHosts []string // test targets on private networks, e.g. "localhost:3999"
	DenyHosts  []string // never reachable: shiplog itself
	Slots      int      // browser contexts this process runs at once (live + replay)
	PerUser    int      // live sessions per user
	Idle       time.Duration
	Glide      time.Duration
	Model      Model
	// UserProvider, when set, supplies a user's own model if Model has no provider
	// (each user brings an API key). A nil provider means that user has none.
	UserProvider func(ctx context.Context, userID string) (Provider, error)
}

var (
	ErrNoSession = errors.New("no such session")
	ErrCapacity  = errors.New("all browsers are busy; try again in a minute")
	ErrUserLimit = errors.New("you already have the maximum number of live sessions; close one first")
	ErrNoModel   = errors.New("the browser agent is not configured on this server (no Anthropic credentials)")
)

// Manager owns Chrome, the egress proxy, live sessions and the replay worker.
type Manager struct {
	cfg   Config
	slots chan struct{}

	mu       sync.Mutex
	browser  *Browser
	egress   *Egress
	sessions map[string]*Session
	closed   bool
}

// NewManager validates cfg; Chrome starts on first use.
func NewManager(cfg Config) *Manager {
	cfg.Slots = max(cfg.Slots, 1)
	cfg.PerUser = max(cfg.PerUser, 1)
	if cfg.Idle <= 0 {
		cfg.Idle = 10 * time.Minute
	}
	return &Manager{cfg: cfg, slots: make(chan struct{}, cfg.Slots), sessions: map[string]*Session{}}
}

// HasModel reports whether live sessions can run.
func (m *Manager) HasModel() bool { return m.cfg.Model.Provider != nil || m.cfg.UserProvider != nil }

// chrome returns the running browser, (re)starting it if it is not running.
func (m *Manager) chrome() (*Browser, *Egress, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, ErrClosed
	}
	if m.egress == nil {
		eg, err := NewEgress(m.cfg.AllowHosts, m.cfg.DenyHosts)
		if err != nil {
			return nil, nil, err
		}
		m.egress = eg
	}
	if m.browser == nil || m.browser.ctx.Err() != nil {
		b, err := NewBrowser(m.cfg.ChromePath, m.egress.Addr(), m.cfg.NoSandbox)
		if err != nil {
			slog.Error("agent: start chrome", "error", err)
			return nil, nil, errors.New("the browser could not start on this server")
		}
		m.browser = b
	}
	return m.browser, m.egress, nil
}

func (m *Manager) acquire() bool {
	select {
	case m.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (m *Manager) release() { <-m.slots }

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Create opens a live session for a user.
func (m *Manager) Create(ctx context.Context, userID string) (*Session, error) {
	model := m.cfg.Model
	if model.Provider == nil && m.cfg.UserProvider != nil {
		p, err := m.cfg.UserProvider(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("load user model: %w", err)
		}
		model.Provider = p
	}
	if model.Provider == nil {
		return nil, ErrNoModel
	}
	m.mu.Lock()
	n := 0
	for _, s := range m.sessions {
		if s.UserID == userID {
			n++
		}
	}
	m.mu.Unlock()
	if n >= m.cfg.PerUser {
		return nil, ErrUserLimit
	}
	if !m.acquire() {
		return nil, ErrCapacity
	}
	b, eg, err := m.chrome()
	if err != nil {
		m.release()
		return nil, err
	}
	tab, err := b.NewTab()
	if err != nil {
		m.release()
		return nil, fmt.Errorf("open browser tab: %w", err)
	}
	s := newSession(newID(), userID, model, tab, eg, m.cfg.Glide)
	m.mu.Lock()
	m.sessions[s.ID] = s
	m.mu.Unlock()
	return s, nil
}

// Get returns the user's session; another user's id is reported as missing.
func (m *Manager) Get(userID, id string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok || s.UserID != userID {
		return nil, ErrNoSession
	}
	return s, nil
}

// List returns the user's live session ids.
func (m *Manager) List(userID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for id, s := range m.sessions {
		if s.UserID == userID {
			out = append(out, id)
		}
	}
	return out
}

// Close ends a user's session and frees its browser context.
func (m *Manager) Close(userID, id string) error {
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok || s.UserID != userID {
		m.mu.Unlock()
		return ErrNoSession
	}
	delete(m.sessions, id)
	m.mu.Unlock()
	s.close()
	m.release()
	return nil
}

// Reap closes sessions nobody watched or used for cfg.Idle, until ctx ends.
func (m *Manager) Reap(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.mu.Lock()
		var idle []*Session
		for _, s := range m.sessions {
			s.mu.Lock()
			if len(s.subs) == 0 && s.state != "working" && time.Since(s.lastActive) > m.cfg.Idle {
				idle = append(idle, s)
			}
			s.mu.Unlock()
		}
		m.mu.Unlock()
		for _, s := range idle {
			_ = m.Close(s.UserID, s.ID)
		}
	}
}

// Work runs queued replays until ctx ends. Each claimed run takes a slot, so
// replays and live sessions share this process's browser capacity. Run more
// shiplog processes against the same database to add capacity.
func (m *Manager) Work(ctx context.Context, store *Store) {
	for ctx.Err() == nil {
		if !m.acquire() {
			sleep(ctx, 2*time.Second)
			continue
		}
		id, spec, ok, err := store.claim(ctx)
		if err != nil || !ok {
			m.release()
			if err != nil && ctx.Err() == nil {
				slog.Error("agent: claim run", "error", err)
			}
			sleep(ctx, 2*time.Second)
			continue
		}
		go func() {
			defer m.release()
			res, runErr := m.replay(ctx, spec)
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := store.finish(fctx, id, res, runErr); err != nil {
				slog.Error("agent: finish run", "run", id, "error", err)
			}
		}()
	}
}

func (m *Manager) replay(ctx context.Context, spec Spec) (RunResult, error) {
	b, eg, err := m.chrome()
	if err != nil {
		return RunResult{}, err
	}
	tab, err := b.NewTab()
	if err != nil {
		return RunResult{}, fmt.Errorf("open browser tab: %w", err)
	}
	defer tab.Close()
	// ponytail: one run must finish inside its claim; heartbeat the claim if tests grow past ~150 steps.
	rctx, cancel := context.WithTimeout(ctx, claimFor-15*time.Second)
	defer cancel()
	return Replay(rctx, tab, eg, spec, nil), nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// Shutdown closes every session, Chrome and the proxy.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	sessions := m.sessions
	m.sessions = map[string]*Session{}
	b, eg := m.browser, m.egress
	m.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
	if b != nil {
		b.Close()
	}
	if eg != nil {
		_ = eg.Close()
	}
}
