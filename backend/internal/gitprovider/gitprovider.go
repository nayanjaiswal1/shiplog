// Package gitprovider is the git host behind tasks' branches, pull requests
// and PR previews (design §4, §11, §12). The API uses it; the runner never
// does (it gets a push token from the API). GitHub (ghprovider) is the one
// host today; every implementation, and the in-memory Fake, passes
// gitprovidertest.Run. Contract: openspec/changes/m5/contracts.md §4.
package gitprovider

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNoApp means the workspace has no usable App installation
	// (none, or suspended). Pushing and PRs need one: a user's own token
	// is never handed out.
	ErrNoApp = errors.New("gitprovider: no usable app installation")
	// ErrPermission means the installation has not granted what the call
	// needs (contents or pull requests write), or the repo is not in it.
	ErrPermission = errors.New("gitprovider: permission not granted")
	// ErrNotFound means no such repo, PR or comment.
	ErrNotFound = errors.New("gitprovider: not found")
)

// PR states.
const (
	PROpen   = "open"
	PRClosed = "closed" // closed without merging
	PRMerged = "merged"
)

// PushToken can write only one repo and expires within an hour.
type PushToken struct {
	Token     string
	ExpiresAt time.Time
	Username  string // goes with Token in HTTP basic auth
	Remote    string // HTTPS git URL of the repo
	RevokeURL string // DELETE with the token as bearer revokes it; "" when the host has none
}

// PR is a pull request as the host reports it.
type PR struct {
	Repo    string // owner/name, lower case
	Number  int
	URL     string // web page
	Title   string
	State   string // PROpen | PRClosed | PRMerged
	Draft   bool
	HeadRef string // branch name in the head repo
	HeadSHA string // 40 hex
	BaseRef string
	// Fork is true when the head lives in another repo.
	Fork bool
	// Labels are the label names, lower case, sorted; never nil.
	Labels []string
}

// PRInput opens a PR from Head to Base in Repo.
type PRInput struct {
	Repo  string
	Head  string // branch in Repo
	Base  string
	Title string // 1..256 characters
	Body  string // at most 65536 bytes
	Draft bool
}

// Provider is one git host, acting for one workspace's installation.
type Provider interface {
	// PushToken mints a token that can write repo's contents only.
	PushToken(ctx context.Context, repo string) (PushToken, error)
	// CloneToken (milestone 6) mints a token that can only read repo's
	// contents, for the runner's bare repo cache. RevokeURL is set as for
	// PushToken; the token is never logged or stored.
	CloneToken(ctx context.Context, repo string) (PushToken, error)
	// OpenPR opens a PR. Idempotent: when an open PR from in.Head to
	// in.Base exists, it returns that one unchanged.
	OpenPR(ctx context.Context, in PRInput) (PR, error)
	// GetPR reads one PR; ErrNotFound when it does not exist.
	GetPR(ctx context.Context, repo string, number int) (PR, error)
	// ListOpenPRs lists repo's open PRs, at most MaxOpenPRs. With etag set
	// and nothing changed it returns notModified and no PRs.
	ListOpenPRs(ctx context.Context, repo, etag string) (prs []PR, newETag string, notModified bool, err error)
	// UpsertComment makes the PR's one comment holding marker say body
	// (body must contain marker). id is the comment written last time (0:
	// none); when it is gone the comment is found by marker or created.
	// It returns the comment's id.
	UpsertComment(ctx context.Context, repo string, number int, id int64, marker, body string) (int64, error)
}

// MaxOpenPRs bounds ListOpenPRs.
//
// ponytail: a repo with more open PRs gets previews for its first
// MaxOpenPRs (newest first) from the one-minute check; webhooks still
// cover all of them. Raise it, or page across checks, if that matters.
const MaxOpenPRs = 300

// Factory returns the provider of a workspace, or ErrNoApp.
type Factory func(ctx context.Context, workspaceID string) (Provider, error)
