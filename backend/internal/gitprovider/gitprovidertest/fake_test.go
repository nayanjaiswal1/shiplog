package gitprovidertest

import (
	"context"
	"errors"
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
)

func TestFake(t *testing.T) {
	ctx := context.Background()
	f := NewFake("o/r")
	pr, err := f.OpenPR(ctx, gitprovider.PRInput{Repo: "o/r", Head: "task/1-x", Base: "main", Title: "T"})
	if err != nil || pr.Number != 1 || pr.State != gitprovider.PROpen {
		t.Fatalf("open: %+v %v", pr, err)
	}
	again, _ := f.OpenPR(ctx, gitprovider.PRInput{Repo: "o/r", Head: "task/1-x", Base: "main", Title: "Other"})
	if again.Number != 1 || again.Title != "T" {
		t.Fatalf("open twice made %+v", again)
	}
	id, err := f.UpsertComment(ctx, "o/r", 1, 0, "<!-- m -->", "a <!-- m -->")
	if err != nil {
		t.Fatal(err)
	}
	f.DeleteComment("o/r", 1, id)
	id2, _ := f.UpsertComment(ctx, "o/r", 1, id, "<!-- m -->", "b <!-- m -->")
	id3, _ := f.UpsertComment(ctx, "o/r", 1, 0, "<!-- m -->", "c <!-- m -->")
	if cs := f.Comments("o/r", 1); len(cs) != 1 || id2 != id3 || cs[id3] != "c <!-- m -->" {
		t.Fatalf("comments %v %d %d", cs, id2, id3)
	}
	prs, etag, nm, err := f.ListOpenPRs(ctx, "o/r", "")
	if err != nil || nm || len(prs) != 1 {
		t.Fatalf("list %v %v %v", prs, nm, err)
	}
	if _, _, nm, _ := f.ListOpenPRs(ctx, "o/r", etag); !nm {
		t.Fatal("unchanged list not reported as such")
	}
	f.Deny("o/r")
	if _, err := f.PushToken(ctx, "o/r"); !errors.Is(err, gitprovider.ErrPermission) {
		t.Fatalf("denied token: %v", err)
	}
	if _, err := f.GetPR(ctx, "o/x", 1); !errors.Is(err, gitprovider.ErrNotFound) {
		t.Fatalf("unknown repo: %v", err)
	}
}
