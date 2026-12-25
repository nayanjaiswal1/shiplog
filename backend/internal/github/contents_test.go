package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFileAt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/vnd.github.raw+json" {
			t.Errorf("accept %q", r.Header.Get("Accept"))
		}
		switch {
		case r.URL.Path == "/repos/o/r/contents/.shiplog/preview.yml" && r.URL.Query().Get("ref") == "feat/x":
			_, _ = w.Write([]byte("version: 1\n"))
		case r.URL.Path == "/repos/o/r/contents/big.txt":
			w.Header().Set("Transfer-Encoding", "chunked") // no Content-Length: the read cap must hold
			_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()
	if b, err := c.FileAt(ctx, "o/r", "feat/x", ".shiplog/preview.yml", 64); err != nil || string(b) != "version: 1\n" {
		t.Fatalf("file: %q %v", b, err)
	}
	if _, err := c.FileAt(ctx, "o/r", "main", ".shiplog/preview.yml", 64); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing file: %v", err)
	}
	if _, err := c.FileAt(ctx, "o/r", "main", "big.txt", 99); !errors.Is(err, ErrTooLarge) {
		t.Errorf("large file: %v", err)
	}
	if b, err := c.FileAt(ctx, "o/r", "main", "big.txt", 100); err != nil || len(b) != 100 {
		t.Errorf("file at the cap: %d %v", len(b), err)
	}
}
