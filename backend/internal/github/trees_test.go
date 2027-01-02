package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTree(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/git/trees/abc" || r.URL.Query().Get("recursive") != "1" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"truncated":false,"tree":[{"path":"a","type":"tree"},{"path":"a/x.go","type":"blob","size":5},
			{"path":"sub","type":"commit"},{"path":"b.md","type":"blob","size":7},{"path":"c","type":"blob","size":1}]}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	files, cut, err := c.Tree(context.Background(), "o/r", "abc", 10)
	if err != nil || cut || len(files) != 3 || files[0] != (TreeFile{Path: "a/x.go", Size: 5}) || files[2].Path != "c" {
		t.Fatalf("got %+v %v %v", files, cut, err)
	}
	files, cut, err = c.Tree(context.Background(), "o/r", "abc", 2)
	if err != nil || !cut || len(files) != 2 || files[1].Path != "b.md" {
		t.Fatalf("capped: %+v %v %v", files, cut, err)
	}
	if _, _, err := c.Tree(context.Background(), "o/r", "zzz", 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}
