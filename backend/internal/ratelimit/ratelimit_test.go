package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFixedWindow(t *testing.T) {
	now := time.Unix(1_000, 0)
	l := New(2, time.Minute)
	l.now = func() time.Time { return now }

	for i := range 2 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("hit %d denied", i+1)
		}
	}
	now = now.Add(20 * time.Second)
	if ok, wait := l.Allow("a"); ok || wait != 40*time.Second {
		t.Fatalf("third hit: ok=%v wait=%v, want denied for 40s", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("another key shares the limit")
	}
	now = now.Add(40 * time.Second)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("not allowed again after the window")
	}
	// "b" started 40s ago and is still live; nothing else may linger.
	if len(l.hits) != 2 {
		t.Fatalf("%d keys kept, want 2", len(l.hits))
	}
	now = now.Add(2 * time.Minute)
	l.Allow("c")
	if len(l.hits) != 1 {
		t.Fatalf("expired keys not swept: %d left", len(l.hits))
	}
}

func TestMiddlewareKeysIPv6ByPrefix(t *testing.T) {
	l := New(1, time.Minute)
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	do := func(addr string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.RemoteAddr = addr
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := do("[2001:db8:1:2::1]:443"); w.Code != http.StatusOK {
		t.Fatalf("first request: %d", w.Code)
	}
	w := do("[2001:db8:1:2:ffff::9]:443")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("same /64: %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	if w := do("[2001:db8:1:3::1]:443"); w.Code != http.StatusOK {
		t.Fatalf("other /64 limited: %d", w.Code)
	}
	if w := do("203.0.113.7:5000"); w.Code != http.StatusOK {
		t.Fatalf("IPv4 limited: %d", w.Code)
	}
}
