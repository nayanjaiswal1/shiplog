package gitprovidertest

import (
	"testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/gitprovider"
)

func TestRunOnFake(t *testing.T) {
	Run(t, func(t *testing.T) Env {
		const repo = "o/r"
		f := NewFake(repo)
		return Env{
			Provider:      f,
			Repo:          repo,
			AddPR:         func(pr gitprovider.PR) { f.AddPR(pr) },
			Deny:          func() { f.Deny(repo) },
			DeleteComment: func(n int, id int64) { f.DeleteComment(repo, n, id) },
			Comments:      func(n int) map[int64]string { return f.Comments(repo, n) },
		}
	})
}
