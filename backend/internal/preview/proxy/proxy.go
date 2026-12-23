// Package proxy serves preview traffic: it turns a ticket from the API into
// a host-only cookie, checks that cookie on every request and forwards the
// request (WebSockets included) to the task's public service.
package proxy

import (
	"context"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Route is where one preview host goes.
type Route struct {
	Address string // "host:port" of the public service, from runtime.Address
	Key     []byte // the task's preview key; checks tickets and cookies
	// Asleep (milestone 6): the preview's services are scaled to zero.
	// Nothing is forwarded; a wake request calls the table's wake hook.
	Asleep bool
}

// Table maps a preview host (first DNS label) to its route. The runner loop
// puts a route when a task is starting, ready or asleep and removes it
// otherwise. It also keeps when each host was last visited.
type Table struct {
	mu     sync.RWMutex
	m      map[string]Route
	visits map[string]time.Time
	wake   func(host string)
}

// NewTable returns an empty table.
func NewTable() *Table { return &Table{m: map[string]Route{}, visits: map[string]time.Time{}} }

// SetWake sets the hook a wake request of an asleep route calls (with the
// host); it must not block.
func (t *Table) SetWake(f func(host string)) {
	t.mu.Lock()
	t.wake = f
	t.mu.Unlock()
}

// Visit records a visit of host now (milestone 6 idle clock).
func (t *Table) Visit(host string) {
	t.mu.Lock()
	t.visits[host] = time.Now()
	t.mu.Unlock()
}

// LastVisit is when host was last visited; zero when never.
func (t *Table) LastVisit(host string) time.Time {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.visits[host]
}

// Put adds or replaces the route of host.
func (t *Table) Put(host string, r Route) {
	t.mu.Lock()
	t.m[host] = r
	t.mu.Unlock()
}

// Remove drops host and its last visit; removing a missing host is a
// no-op.
func (t *Table) Remove(host string) {
	t.mu.Lock()
	delete(t.m, host)
	delete(t.visits, host)
	t.mu.Unlock()
}

func (t *Table) wakeHook() func(string) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.wake
}

// Lookup returns the route of host.
func (t *Table) Lookup(host string) (Route, bool) {
	t.mu.RLock()
	r, ok := t.m[host]
	t.mu.RUnlock()
	return r, ok
}

// Proxy is the preview HTTP handler.
type Proxy struct {
	table  *Table
	secure bool // preview URL is https: cookie gets Secure, X-Forwarded-Proto is https
	rp     *httputil.ReverseProxy
}

// New returns the proxy. secure is true when the preview URL template is https.
func New(table *Table, secure bool) *Proxy {
	p := &Proxy{table: table, secure: secure}
	proto := "http"
	if secure {
		proto = "https"
	}
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			addr := pr.In.Context().Value(addrKey{}).(string)
			pr.SetURL(&url.URL{Scheme: "http", Host: addr})
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			// TLS ends at the ingress, so the request's own scheme is wrong.
			pr.Out.Header.Set("X-Forwarded-Proto", proto)
			stripCookie(pr.Out.Header)
		},
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:          200,
			MaxIdleConnsPerHost:   20,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: 5 * time.Minute, // dev servers compile on the first request
		},
		// Dev servers stream (event streams, chunked builds): flush at once.
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			filterSetCookie(res.Header, hostOnly(res.Request.Host))
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Warn("preview upstream", "host", r.Host, "error", err)
			page(w, http.StatusBadGateway, "The preview is not answering", "It may still be starting. Try again in a moment.")
		},
	}
	return p
}

type addrKey struct{}

const expiredMsg = "This link has expired. Open the preview again from shiplog."

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := hostOnly(r.Host)
	label, _, _ := strings.Cut(host, ".")
	route, ok := p.table.Lookup(label)
	if !ok || !runnerapi.ValidHost(label) {
		page(w, http.StatusNotFound, "No such preview", "This preview does not exist or is not running.")
		return
	}
	now := time.Now()
	if r.URL.Path == runnerapi.TicketPath {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			page(w, http.StatusMethodNotAllowed, "Method not allowed", "")
			return
		}
		if runnerapi.CheckTicket(route.Key, label, r.URL.Query().Get(runnerapi.TicketParam), now) != nil {
			page(w, http.StatusForbidden, "Link expired", expiredMsg)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     runnerapi.CookieName,
			Value:    runnerapi.NewCookie(route.Key, label, now),
			Path:     "/",
			MaxAge:   int(runnerapi.CookieTTL / time.Second),
			HttpOnly: true,
			Secure:   p.secure,
			SameSite: http.SameSiteLaxMode,
		})
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !hasGoodCookie(r, route.Key, label, now) {
		page(w, http.StatusForbidden, "Link expired", expiredMsg)
		return
	}
	live := liveReload(r)
	if route.Asleep {
		// A background tab's reconnect loop must not keep a forgotten
		// preview up: only a page load wakes it.
		if !live && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(r.Header.Get("Sec-Fetch-Mode") == "" || r.Header.Get("Sec-Fetch-Mode") == "navigate") {
			if wake := p.table.wakeHook(); wake != nil {
				wake(label)
			}
			w.Header().Set("Retry-After", "3")
			pageHead(w, http.StatusServiceUnavailable, "Waking up",
				"This preview was asleep and is starting again. This page reloads by itself.", `<meta http-equiv="refresh" content="3">`)
			return
		}
		page(w, http.StatusServiceUnavailable, "This preview is asleep", "Open it in a browser tab to wake it.")
		return
	}
	if !live {
		p.table.Visit(label)
	}
	p.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), addrKey{}, route.Address)))
}

// liveReload reports a request that neither counts as a visit nor wakes a
// preview: WebSocket upgrades and dev-server live-reload streams and pings.
func liveReload(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return true
	}
	for _, v := range r.Header.Values("Accept") {
		for _, part := range strings.Split(v, ",") {
			mt, _, _ := strings.Cut(strings.TrimSpace(part), ";")
			if mt = strings.ToLower(strings.TrimSpace(mt)); mt == "text/event-stream" || mt == "text/x-vite-ping" {
				return true
			}
		}
	}
	return false
}

func hasGoodCookie(r *http.Request, key []byte, label string, now time.Time) bool {
	for _, c := range r.CookiesNamed(runnerapi.CookieName) {
		if runnerapi.CheckCookie(key, label, c.Value, now) == nil {
			return true
		}
	}
	return false
}

// hostOnly lower-cases h and drops a port.
func hostOnly(h string) string {
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

// stripCookie removes the proxy's own cookie from the Cookie header, leaving
// every other cookie exactly as the browser sent it.
func stripCookie(h http.Header) {
	vals := h.Values("Cookie")
	if len(vals) == 0 {
		return
	}
	kept := make([]string, 0, 4)
	for _, v := range vals {
		for _, part := range strings.Split(v, ";") {
			part = strings.TrimSpace(part)
			name, _, _ := strings.Cut(part, "=")
			if part == "" || strings.TrimSpace(name) == runnerapi.CookieName {
				continue
			}
			kept = append(kept, part)
		}
	}
	h.Del("Cookie")
	if len(kept) > 0 {
		h.Set("Cookie", strings.Join(kept, "; "))
	}
}

// filterSetCookie drops cookies that the preview may not set: a Domain other
// than the preview host itself (it would reach sibling previews or the
// dashboard's domain), the proxy's own cookie name, and unparsable ones.
func filterSetCookie(h http.Header, host string) {
	vals := h.Values("Set-Cookie")
	if len(vals) == 0 {
		return
	}
	kept := make([]string, 0, len(vals))
	for _, v := range vals {
		c, err := http.ParseSetCookie(v)
		if err != nil || c.Name == runnerapi.CookieName {
			continue
		}
		if d := strings.ToLower(strings.TrimPrefix(c.Domain, ".")); d != "" && d != host {
			continue
		}
		kept = append(kept, v)
	}
	h.Del("Set-Cookie")
	for _, v := range kept {
		h.Add("Set-Cookie", v)
	}
}

// page writes a small self-contained HTML error page.
func page(w http.ResponseWriter, status int, title, msg string) { pageHead(w, status, title, msg, "") }

// pageHead is page with extra trusted markup in <head> (no script: the
// CSP allows none).
func pageHead(w http.ResponseWriter, status int, title, msg, head string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	t := html.EscapeString(title)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width,initial-scale=1"><title>` + t + `</title>` + head +
		`<style>:root{color-scheme:light dark}body{font:16px/1.5 system-ui,sans-serif;max-width:32rem;margin:15vh auto;padding:0 16px}` +
		`small{opacity:.6}</style></head><body><h1>` + t + `</h1><p>` + html.EscapeString(msg) + `</p>` +
		`<small>shiplog preview · ` + strconv.Itoa(status) + `</small></body></html>`))
}
