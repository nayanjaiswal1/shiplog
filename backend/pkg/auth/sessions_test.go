package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/pkg/db/dbtest"
)

const testUser = "00000000-0000-0000-0000-000000000001"

func newTestSessions(t *testing.T) *Sessions {
	pool := dbtest.New(t, nil)
	dbtest.Exec(t, pool, `CREATE TABLE sessions (
		id BIGSERIAL PRIMARY KEY, user_id UUID NOT NULL, token_hash TEXT NOT NULL UNIQUE, family_id UUID NOT NULL,
		expires_at TIMESTAMPTZ NOT NULL, rotated_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`)
	s, err := New(Config{
		JWTSecret: strings.Repeat("j", 32), CookieSecret: strings.Repeat("c", 32),
		AccessTTL: time.Minute, RefreshTTL: time.Hour, ReuseGrace: time.Minute, RefreshTable: "sessions",
	}, pool)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func cookies(rec *httptest.ResponseRecorder) map[string]string {
	out := map[string]string{}
	for _, c := range rec.Result().Cookies() {
		out[c.Name] = c.Value
	}
	return out
}

func request(method, path string, jar map[string]string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	for n, v := range jar {
		r.AddCookie(&http.Cookie{Name: n, Value: v})
	}
	r.Header.Set(CSRFHeader, jar[CSRFCookie])
	return r
}

func refresh(s *Sessions, jar map[string]string) (int, map[string]string) {
	rec := httptest.NewRecorder()
	s.RequireCSRF(http.HandlerFunc(s.HandleRefresh)).ServeHTTP(rec, request(http.MethodPost, "/refresh", jar))
	return rec.Code, cookies(rec)
}

func authed(s *Sessions, jar map[string]string) int {
	rec := httptest.NewRecorder()
	s.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, _ := UserID(r.Context()); id != testUser {
			w.WriteHeader(http.StatusTeapot)
		}
	})).ServeHTTP(rec, request(http.MethodGet, "/me", jar))
	return rec.Code
}

func TestSessionRotationReuseAndLogout(t *testing.T) {
	s := newTestSessions(t)
	rec := httptest.NewRecorder()
	if err := s.Start(context.Background(), rec, testUser); err != nil {
		t.Fatal(err)
	}
	first := cookies(rec)
	if code := authed(s, first); code != http.StatusOK {
		t.Fatalf("fresh session: got %d", code)
	}

	code, second := refresh(s, first)
	if code != http.StatusOK || second[RefreshCookie] == first[RefreshCookie] {
		t.Fatalf("rotate: code %d, token changed %v", code, second[RefreshCookie] != first[RefreshCookie])
	}
	// A second tab replaying the old token inside the grace window gets the same successor.
	code, replay := refresh(s, first)
	if code != http.StatusOK || replay[RefreshCookie] != second[RefreshCookie] {
		t.Fatalf("grace replay: code %d, same successor %v", code, replay[RefreshCookie] == second[RefreshCookie])
	}

	// Outside the grace window a replay is theft: the whole family dies.
	dbtest.Exec(t, s.pool, `UPDATE sessions SET rotated_at = now() - interval '1 hour' WHERE rotated_at IS NOT NULL`)
	if code, _ := refresh(s, first); code != http.StatusUnauthorized {
		t.Fatalf("stale replay: got %d", code)
	}
	if code := authed(s, second); code != http.StatusUnauthorized {
		t.Fatalf("access after family revoke: got %d", code)
	}

	// Logout revokes at once, even though the access JWT has not expired.
	rec = httptest.NewRecorder()
	if err := s.Start(context.Background(), rec, testUser); err != nil {
		t.Fatal(err)
	}
	jar := cookies(rec)
	rec = httptest.NewRecorder()
	s.RequireCSRF(http.HandlerFunc(s.HandleLogout)).ServeHTTP(rec, request(http.MethodPost, "/logout", jar))
	if rec.Code != http.StatusOK {
		t.Fatalf("logout: got %d", rec.Code)
	}
	if code := authed(s, jar); code != http.StatusUnauthorized {
		t.Fatalf("access after logout: got %d", code)
	}
}

func TestCSRFRequiresMatchingSignedToken(t *testing.T) {
	s := newTestSessions(t)
	tok, _ := s.CreateCSRFToken()
	other, _ := s.CreateCSRFToken()
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, c := range []struct {
		cookie, header string
		want           int
	}{
		{tok, tok, http.StatusOK},
		{tok, other, http.StatusForbidden},
		{tok, "", http.StatusForbidden},
		{"forged.sig", "forged.sig", http.StatusForbidden},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.AddCookie(&http.Cookie{Name: CSRFCookie, Value: c.cookie})
		r.Header.Set(CSRFHeader, c.header)
		rec := httptest.NewRecorder()
		s.RequireCSRF(ok).ServeHTTP(rec, r)
		if rec.Code != c.want {
			t.Errorf("cookie %q header %q: got %d want %d", c.cookie, c.header, rec.Code, c.want)
		}
	}
}
