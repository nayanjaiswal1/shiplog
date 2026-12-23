package gitprovidertest

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
)

// Env is one fresh host for a run of the contract.
type Env struct {
	Provider gitprovider.Provider
	// Repo is a repo (owner/name, lower case) the provider may use.
	Repo string
	// AddPR stores or replaces a PR of Repo on the host, as if a person had
	// opened or changed it. pr.Labels are lower case and sorted.
	AddPR func(pr gitprovider.PR)
	// Deny makes the host refuse writes to Repo (tokens with write
	// permissions are not granted); reads keep working.
	Deny func()
	// DeleteComment removes a comment, as a person on the host could.
	DeleteComment func(number int, id int64)
	// Comments returns a PR's comments by id.
	Comments func(number int) map[int64]string
}

// Run checks the gitprovider.Provider contract (contracts.md §4) against
// fresh envs from newEnv.
func Run(t *testing.T, newEnv func(t *testing.T) Env) {
	ctx := context.Background()
	sha := strings.Repeat("a", 40)
	pr := func(e Env, n int, state string, fork bool, labels ...string) gitprovider.PR {
		if labels == nil {
			labels = []string{}
		}
		p := gitprovider.PR{Repo: e.Repo, Number: n, URL: "https://example.com/" + e.Repo + "/pull/" + strconv.Itoa(n),
			Title: "PR " + state, State: state, HeadRef: "feature-" + state, HeadSHA: sha, BaseRef: "main", Fork: fork, Labels: labels}
		e.AddPR(p)
		return p
	}

	t.Run("push token", func(t *testing.T) {
		e := newEnv(t)
		tok, err := e.Provider.PushToken(ctx, e.Repo)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(tok.Remote)
		if tok.Token == "" || tok.Username == "" || !tok.ExpiresAt.After(time.Now()) || err != nil || u.Scheme != "https" || !strings.Contains(u.Path, e.Repo) {
			t.Fatalf("push token %+v", tok)
		}
	})

	t.Run("clone token", func(t *testing.T) {
		e := newEnv(t)
		tok, err := e.Provider.CloneToken(ctx, e.Repo)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(tok.Remote)
		if tok.Token == "" || tok.Username == "" || !tok.ExpiresAt.After(time.Now()) || err != nil || u.Scheme != "https" || !strings.Contains(u.Path, e.Repo) {
			t.Fatalf("clone token %+v", tok)
		}
		// Deny takes write permissions only: reading still works.
		e.Deny()
		if _, err := e.Provider.CloneToken(ctx, e.Repo); err != nil {
			t.Fatalf("clone token after deny: %v", err)
		}
	})

	t.Run("denied", func(t *testing.T) {
		e := newEnv(t)
		pr(e, 7, gitprovider.PROpen, false)
		e.Deny()
		if _, err := e.Provider.PushToken(ctx, e.Repo); !errors.Is(err, gitprovider.ErrPermission) {
			t.Errorf("push token: %v", err)
		}
		if _, err := e.Provider.OpenPR(ctx, gitprovider.PRInput{Repo: e.Repo, Head: "task/1", Base: "main", Title: "T"}); !errors.Is(err, gitprovider.ErrPermission) {
			t.Errorf("open pr: %v", err)
		}
		if _, err := e.Provider.UpsertComment(ctx, e.Repo, 7, 0, "<!-- m -->", "x <!-- m -->"); !errors.Is(err, gitprovider.ErrPermission) {
			t.Errorf("comment: %v", err)
		}
		if got, err := e.Provider.GetPR(ctx, e.Repo, 7); err != nil || got.Number != 7 {
			t.Errorf("read after deny: %+v %v", got, err)
		}
	})

	t.Run("open pr twice", func(t *testing.T) {
		e := newEnv(t)
		in := gitprovider.PRInput{Repo: e.Repo, Head: "task/1-fix", Base: "main", Title: "Fix it", Body: "body", Draft: true}
		a, err := e.Provider.OpenPR(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if a.Number <= 0 || a.State != gitprovider.PROpen || !a.Draft || a.HeadRef != in.Head || a.BaseRef != in.Base || a.Fork || a.Labels == nil || a.Repo != e.Repo {
			t.Fatalf("opened %+v", a)
		}
		in.Title = "Other title"
		b, err := e.Provider.OpenPR(ctx, in)
		if err != nil || b.Number != a.Number || b.Title != "Fix it" {
			t.Fatalf("second open: %+v %v", b, err)
		}
		if _, err := e.Provider.OpenPR(ctx, gitprovider.PRInput{Repo: e.Repo, Head: "x", Base: "main"}); err == nil {
			t.Error("pr without a title opened")
		}
	})

	t.Run("get pr", func(t *testing.T) {
		e := newEnv(t)
		want := []gitprovider.PR{
			pr(e, 11, gitprovider.PROpen, false, "preview", "ship"),
			pr(e, 12, gitprovider.PRClosed, false),
			pr(e, 13, gitprovider.PRMerged, false),
			pr(e, 14, gitprovider.PROpen, true),
		}
		for _, w := range want {
			got, err := e.Provider.GetPR(ctx, e.Repo, w.Number)
			if err != nil {
				t.Fatalf("pr %d: %v", w.Number, err)
			}
			if got.State != w.State || got.Fork != w.Fork || !slices.Equal(got.Labels, w.Labels) || got.Labels == nil ||
				got.HeadRef != w.HeadRef || got.HeadSHA != w.HeadSHA || got.BaseRef != w.BaseRef || got.Title != w.Title || got.Repo != e.Repo {
				t.Errorf("pr %d = %+v, want %+v", w.Number, got, w)
			}
		}
		if _, err := e.Provider.GetPR(ctx, e.Repo, 999); !errors.Is(err, gitprovider.ErrNotFound) {
			t.Errorf("unknown pr: %v", err)
		}
	})

	t.Run("list open prs", func(t *testing.T) {
		e := newEnv(t)
		pr(e, 21, gitprovider.PROpen, false)
		pr(e, 22, gitprovider.PRClosed, false)
		pr(e, 23, gitprovider.PRMerged, false)
		pr(e, 24, gitprovider.PROpen, true, "preview")
		prs, etag, nm, err := e.Provider.ListOpenPRs(ctx, e.Repo, "")
		if err != nil || nm || etag == "" {
			t.Fatalf("list: %v %q %v", nm, etag, err)
		}
		var nums []int
		for _, p := range prs {
			if p.State != gitprovider.PROpen || p.Labels == nil {
				t.Errorf("listed %+v", p)
			}
			nums = append(nums, p.Number)
		}
		if !slices.Equal(nums, []int{24, 21}) {
			t.Fatalf("listed %v, want [24 21]", nums)
		}
		if prs, _, nm, err := e.Provider.ListOpenPRs(ctx, e.Repo, etag); err != nil || !nm || len(prs) != 0 {
			t.Fatalf("unchanged list: %v %v %v", prs, nm, err)
		}
		pr(e, 21, gitprovider.PRClosed, false)
		prs, _, nm, err = e.Provider.ListOpenPRs(ctx, e.Repo, etag)
		if err != nil || nm || len(prs) != 1 || prs[0].Number != 24 {
			t.Fatalf("after a close: %v %v %v", prs, nm, err)
		}
	})

	t.Run("upsert comment", func(t *testing.T) {
		e := newEnv(t)
		pr(e, 31, gitprovider.PROpen, false)
		const m = "<!-- shiplog:preview -->"
		one := func(wantID int64, body string) {
			t.Helper()
			cs := e.Comments(31)
			if len(cs) != 1 || cs[wantID] != body {
				t.Fatalf("comments %v, want only %d: %q", cs, wantID, body)
			}
		}
		id, err := e.Provider.UpsertComment(ctx, e.Repo, 31, 0, m, "first "+m)
		if err != nil || id == 0 {
			t.Fatalf("create: %d %v", id, err)
		}
		one(id, "first "+m)
		if got, err := e.Provider.UpsertComment(ctx, e.Repo, 31, id, m, "second "+m); err != nil || got != id {
			t.Fatalf("edit by id: %d %v", got, err)
		}
		one(id, "second "+m)
		// The stored id is lost (0) or stale: the comment is found by marker.
		for _, stale := range []int64{0, id + 1000} {
			if got, err := e.Provider.UpsertComment(ctx, e.Repo, 31, stale, m, "third "+m); err != nil || got != id {
				t.Fatalf("by marker from %d: %d %v", stale, got, err)
			}
		}
		one(id, "third "+m)
		e.DeleteComment(31, id)
		again, err := e.Provider.UpsertComment(ctx, e.Repo, 31, id, m, "fourth "+m)
		if err != nil || again == id {
			t.Fatalf("after delete: %d %v", again, err)
		}
		one(again, "fourth "+m)
		if _, err := e.Provider.UpsertComment(ctx, e.Repo, 31, again, m, "no marker"); err == nil {
			t.Error("body without the marker written")
		}
		one(again, "fourth "+m)
	})
}
