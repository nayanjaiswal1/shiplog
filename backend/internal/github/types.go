package github

import (
	"context"
	"encoding/json"
	"time"
)

// User is GET /user.
type User struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

// Repo is GET /repos/{owner}/{repo}.
type Repo struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
}

// Label is an issue/PR label.
type Label struct {
	Name string `json:"name"`
}

// PullRequest is an item of GET /repos/{o}/{r}/pulls.
type PullRequest struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Labels         []Label    `json:"labels"`
	MergedAt       *time.Time `json:"merged_at"`
	MergeCommitSHA string     `json:"merge_commit_sha"`
	HTMLURL        string     `json:"html_url"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// PRFile is an item of GET /repos/{o}/{r}/pulls/{n}/files.
type PRFile struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// Tag is an item of GET /repos/{o}/{r}/tags.
type Tag struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

// Commit is GET /repos/{o}/{r}/commits/{sha} and an item of a compare.
type Commit struct {
	SHA    string `json:"sha"`
	Commit struct {
		Message   string `json:"message"`
		Committer struct {
			Date time.Time `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
}

// Comparison is GET /repos/{o}/{r}/compare/{base}...{head}.
type Comparison struct {
	TotalCommits int      `json:"total_commits"`
	Commits      []Commit `json:"commits"`
}

// Issue is an item of GET /repos/{o}/{r}/issues (which also lists PRs).
type Issue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	State       string          `json:"state"`
	StateReason string          `json:"state_reason"`
	Labels      []Label         `json:"labels"`
	ClosedAt    *time.Time      `json:"closed_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	HTMLURL     string          `json:"html_url"`
	PullRequest json.RawMessage `json:"pull_request"`
}

// WorkflowRun is an item of GET /repos/{o}/{r}/actions/runs.
type WorkflowRun struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	HeadSHA    string    `json:"head_sha"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	HTMLURL    string    `json:"html_url"`
	CreatedAt  time.Time `json:"created_at"`
}

// CurrentUser returns the token's user.
func (c *Client) CurrentUser(ctx context.Context) (User, error) {
	var u User
	_, err := c.Get(ctx, "/user", "", &u)
	return u, err
}

// Repository returns repo metadata, ErrNotFound when the token cannot see it.
func (c *Client) Repository(ctx context.Context, owner, name string) (Repo, error) {
	var r Repo
	_, err := c.Get(ctx, "/repos/"+owner+"/"+name, "", &r)
	return r, err
}

// UserByLogin returns a public account, ErrNotFound when there is none.
func (c *Client) UserByLogin(ctx context.Context, login string) (User, error) {
	var u User
	_, err := c.Get(ctx, "/users/"+login, "", &u)
	return u, err
}

// OrgMembership is GET /user/memberships/orgs/{org}: the token user's
// membership. ErrNotFound when not a member; ErrForbidden when the token lacks
// read:org.
type OrgMembership struct {
	State string `json:"state"` // "active" or "pending"
	Role  string `json:"role"`  // "admin" or "member"
}

// MyOrgMembership returns the token user's membership in org.
func (c *Client) MyOrgMembership(ctx context.Context, org string) (OrgMembership, error) {
	var m OrgMembership
	_, err := c.Get(ctx, "/user/memberships/orgs/"+org, "", &m)
	return m, err
}
