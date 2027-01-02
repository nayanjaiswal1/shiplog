package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestGetWaitsOutRateLimitAndFollowsPages(t *testing.T) {
	var calls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing token")
		}
		if n == 1 { // primary rate limit, resets now
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Header.Get("If-None-Match") == `"e1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"e1"`)
		w.Header().Set("Link", `<`+srv.URL+`/items?page=2>; rel="next", <`+srv.URL+`/items?page=2>; rel="last"`)
		_, _ = w.Write([]byte(`[1,2]`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok")
	var got []int
	res, err := c.Get(context.Background(), "/items", "", &got)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || res.ETag != `"e1"` || res.Next != srv.URL+"/items?page=2" {
		t.Fatalf("got %v %+v", got, res)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one retry after the rate limit, calls=%d", calls.Load())
	}

	res, err = c.Get(context.Background(), "/items", `"e1"`, &got)
	if err != nil || !res.NotModified {
		t.Fatalf("expected 304 passthrough, got %+v %v", res, err)
	}
}

func TestGetPlainForbiddenIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	var out any
	if _, err := New(srv.URL, "tok").Get(context.Background(), "/x", "", &out); err == nil || calls.Load() != 1 {
		t.Fatalf("plain 403 must fail once, err=%v calls=%d", err, calls.Load())
	}
}

func TestRefCommitTakesBranchesAndTagsOnly(t *testing.T) {
	const (
		head = "1111111111111111111111111111111111111111"
		tag  = "2222222222222222222222222222222222222222"
		tip  = "3333333333333333333333333333333333333333"
	)
	obj := func(w http.ResponseWriter, sha, typ string) {
		_, _ = w.Write([]byte(`{"object":{"sha":"` + sha + `","type":"` + typ + `"}}`))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/git/ref/heads/feat/x":
			obj(w, head, "commit")
		case "/repos/o/r/git/ref/tags/v1":
			obj(w, tag, "tag")
		case "/repos/o/r/git/tags/" + tag:
			obj(w, tip, "commit")
		default: // a fork-network sha served under /commits/ is never asked for
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()
	for ref, want := range map[string]string{"feat/x": head, "v1": tip} {
		if got, err := c.RefCommit(ctx, "o/r", ref); err != nil || got != want {
			t.Errorf("RefCommit(%q) = %q, %v; want %q", ref, got, err, want)
		}
	}
	if _, err := c.RefCommit(ctx, "o/r", tip); !errors.Is(err, ErrNotFound) {
		t.Errorf("a raw commit sha must not resolve, got %v", err)
	}
}
