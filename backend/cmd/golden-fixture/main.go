// Command golden-fixture regenerates internal/core/testdata/lms.json, the
// offline snapshot the golden test runs against: the tag ranges of
// nayanjaiswal1/lms v0.2.0..v0.4.0 and every PR those ranges name.
//
//	GITHUB_TOKEN=$(gh auth token) go run ./cmd/golden-fixture > internal/core/testdata/lms.json
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/nayanjaiswal1/shiplog/backend/internal/core"
	"github.com/nayanjaiswal1/shiplog/backend/internal/github"
)

const repo = "nayanjaiswal1/lms"

var tags = []string{"v0.2.0", "v0.3.0", "v0.4.0"}

var prRef = regexp.MustCompile(`(?:\(#(\d+)\)\s*$|^Merge pull request #(\d+))`)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		return fmt.Errorf("GITHUB_TOKEN is required (GITHUB_TOKEN=$(gh auth token))")
	}
	ctx := context.Background()
	gh := github.New("https://api.github.com", token)

	var out struct {
		Repo string          `json:"repo"`
		Tags []core.TagRange `json:"tags"`
		PRs  []core.PR       `json:"prs"`
	}
	out.Repo = repo
	numbers := map[int]bool{}
	for i, name := range tags {
		var t github.Commit
		if _, err := gh.Get(ctx, "/repos/"+repo+"/commits/"+name, "", &t); err != nil {
			return err
		}
		tr := core.TagRange{Name: name, SHA: t.SHA, Date: t.Commit.Committer.Date, Commits: []core.Commit{}}
		if i > 0 {
			var cmp github.Comparison
			if _, err := gh.Get(ctx, "/repos/"+repo+"/compare/"+tags[i-1]+"..."+name+"?per_page=250", "", &cmp); err != nil {
				return err
			}
			if len(cmp.Commits) != cmp.TotalCommits {
				return fmt.Errorf("%s: got %d of %d commits", name, len(cmp.Commits), cmp.TotalCommits)
			}
			for _, c := range cmp.Commits {
				first, _, _ := strings.Cut(c.Commit.Message, "\n")
				tr.Commits = append(tr.Commits, core.Commit{SHA: c.SHA, Message: first})
				if m := prRef.FindStringSubmatch(first); m != nil {
					n, _ := strconv.Atoi(m[1] + m[2])
					numbers[n] = true
				}
			}
		}
		out.Tags = append(out.Tags, tr)
	}
	for n := 1; len(numbers) > 0; n++ {
		if !numbers[n] {
			continue
		}
		delete(numbers, n)
		var pr github.PullRequest
		if _, err := gh.Get(ctx, fmt.Sprintf("/repos/%s/pulls/%d", repo, n), "", &pr); err != nil {
			return err
		}
		if pr.MergedAt == nil {
			continue
		}
		p := core.PR{Repo: repo, Number: n, Title: pr.Title, URL: pr.HTMLURL, MergedAt: *pr.MergedAt, MergeSHA: pr.MergeCommitSHA, Labels: []string{}}
		for _, l := range pr.Labels {
			p.Labels = append(p.Labels, l.Name)
		}
		next := fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100", repo, n)
		for next != "" {
			var files []github.PRFile
			res, err := gh.Get(ctx, next, "", &files)
			if err != nil {
				return err
			}
			for _, f := range files {
				p.Files = append(p.Files, core.File{Path: f.Filename, Status: f.Status})
			}
			next = res.Next
		}
		out.PRs = append(out.PRs, p)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", " ")
	return enc.Encode(out)
}
