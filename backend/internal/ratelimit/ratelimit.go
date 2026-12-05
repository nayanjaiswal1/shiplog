// Package ratelimit caps requests per client IP on the public, unauthenticated
// endpoints (sign-in, OAuth registration and token, GitHub webhooks).
//
// ponytail: in memory per process, fixed window. With N api replicas a client
// gets up to N×max per window; move to a shared store (kit's Redis limiter, or a
// Postgres counter) when the api scales out past a couple of pods.
package ratelimit

import (
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/nayanjaiswal1/kit/httputil"
	"github.com/nayanjaiswal1/kit/middleware"
)

// Limiter allows max hits per key in each fixed window.
type Limiter struct {
	max    int
	window time.Duration
	now    func() time.Time

	mu    sync.Mutex
	hits  map[string]*bucket
	swept time.Time
}

type bucket struct {
	start time.Time
	n     int
}

// New returns a limiter allowing max hits per key per window.
func New(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, now: time.Now, hits: map[string]*bucket{}}
}

// Allow records a hit for key. Over the limit it reports false and how long
// until the key's window resets.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	// Expired windows are dropped once per window, so the map holds at most the
	// keys seen in the last two windows.
	if now.Sub(l.swept) >= l.window {
		for k, b := range l.hits {
			if now.Sub(b.start) >= l.window {
				delete(l.hits, k)
			}
		}
		l.swept = now
	}
	b := l.hits[key]
	if b == nil || now.Sub(b.start) >= l.window {
		l.hits[key] = &bucket{start: now, n: 1}
		return true, 0
	}
	if b.n >= l.max {
		return false, b.start.Add(l.window).Sub(now)
	}
	b.n++
	return true, 0
}

// Middleware answers 429 with Retry-After once the client IP is over the
// limit. It runs after the trusted-proxy RealIP middleware, so RemoteAddr is
// the client, not the ingress.
func (l *Limiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, wait := l.Allow(clientKey(middleware.ClientIP(r)))
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
			httputil.WriteError(w, http.StatusTooManyRequests, "Too many requests. Retry in a moment.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientKey groups IPv6 clients by /64: one host usually owns the whole
// prefix, so per-address keys would let it rotate past the limit.
func clientKey(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.To4() != nil {
		return ip
	}
	return parsed.Mask(net.CIDRMask(64, 128)).String()
}
