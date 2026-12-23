package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestFindBotCommentStopsAfterMaxPages(t *testing.T) {
	pages := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		w.Header().Set("Link", `<`+srv.URL+`/repos/o/r/issues/1/comments?page=`+strconv.Itoa(pages+1)+`>; rel="next"`)
		body := `[{"id":1,"body":"<!-- m -->","user":{"type":"User"}}]`
		if pages == 4 {
			body = `[{"id":7,"body":"x <!-- m -->","user":{"type":"Bot"}}]`
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	if id, err := c.FindBotComment(context.Background(), "o/r", 1, "<!-- m -->", 3); err != nil || id != 0 || pages != 3 {
		t.Fatalf("3 pages: id %d, %d pages read, %v", id, pages, err)
	}
	pages = 0
	if id, err := c.FindBotComment(context.Background(), "o/r", 1, "<!-- m -->", 10); err != nil || id != 7 || pages != 4 {
		t.Fatalf("found %d after %d pages, %v", id, pages, err)
	}
}
