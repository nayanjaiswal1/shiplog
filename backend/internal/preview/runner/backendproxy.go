package runner

import (
	"crypto/subtle"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// serveBackend is the backend route of UI-only tasks (contract m3 §4.5):
// <CodeBase>/backend/<ui task id>/<Derive(key, "backend")>/<service>/<rest>
// goes to that service of the task's shared backend, path /<rest>, query
// unchanged. WebSockets pass. No new port: task pods reach the code port.
//
// ponytail: the backend URL carries a path prefix; an app that drops the
// path of its backend URL must use full stack. Upgrade: a per-task Service
// in the UI namespace pointing at the runner.
func (r *Runner) serveBackend(w http.ResponseWriter, req *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(req.URL.EscapedPath(), "/backend/"), "/", 4)
	if len(parts) < 3 {
		http.NotFound(w, req)
		return
	}
	id, secret, service := parts[0], parts[1], parts[2]
	rest := ""
	if len(parts) == 4 {
		rest = parts[3]
	}
	path, err := url.PathUnescape(rest)
	if err != nil {
		http.NotFound(w, req)
		return
	}

	r.mu.Lock()
	t, ok := r.latest[id]
	ts := r.states[id]
	valid := ok && ts != nil && isUI(t) &&
		subtle.ConstantTimeCompare([]byte(secret), []byte(runnerapi.Derive(t.key, "backend"))) == 1
	var (
		paused, ready, planned, asleep bool
		port                           int
		rt                             runtime.Runtime
		ns, backendHost                string
	)
	if valid {
		paused = ts.paused
		b := r.latest[t.BackendID]
		b.ID = t.BackendID
		if bs := r.states[t.BackendID]; bs != nil {
			ready = bs.shown == runnerapi.StateReady
			asleep = bs.shown == runnerapi.StateAsleep
			planned = bs.ports != nil
			port = bs.ports[service]
			if asleep && !paused {
				bs.wakeReq = true // milestone 6: a request wakes a sleeping backend
			}
		}
		rt, ns, backendHost = r.rt, r.nsOf(b), b.PreviewHost
	}
	r.mu.Unlock()

	switch {
	case !valid, planned && port == 0:
		http.NotFound(w, req)
		return
	case paused:
		http.Error(w, "This task is becoming full stack: the agent changed a file outside types.ui. Its own backend starts soon.", http.StatusServiceUnavailable)
		return
	case asleep:
		r.kick(r.wakeCtx(), t.BackendID)
		w.Header().Set("Retry-After", "3")
		http.Error(w, "The shared backend was asleep and is starting again.", http.StatusServiceUnavailable)
		return
	case !ready || !planned:
		http.Error(w, "The shared backend is not ready yet.", http.StatusServiceUnavailable)
		return
	}
	// A request through the route is a visit of the backend (milestone 6).
	r.opt.Routes.Visit(backendHost)

	// Dev servers stream and WebSockets stay open: no write deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	target := rt.Address(ns, service, port)
	(&httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "http", target, target
			pr.Out.URL.Path, pr.Out.URL.RawPath = "/"+path, "/"+rest
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			r.log.Warn("backend route", "task", id, "service", service, "error", err)
			http.Error(w, "The shared backend did not answer.", http.StatusBadGateway)
		},
	}).ServeHTTP(w, req)
}
