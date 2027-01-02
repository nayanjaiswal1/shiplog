package runnerapi

import (
	"regexp"
	"strings"
	"time"
)

// Milestone 5: GitHub PRs with preview links. Contract:
// openspec/changes/m5/contracts.md. Change it there first.

// KindPR is the preview of a pull request opened elsewhere (design §12): no
// agent, Ref "pull/<number>", Commit the PR head (for a fork, the last head
// an admin approved). When Commit changes the runner updates the code in
// place: same namespace, link and data.
const KindPR = "pr"

// Paths of milestone 5. {push} is the decimal PushRequest.ID.
const (
	// PathPush: POST PushReport → 204. Moves the task's push on.
	PathPush = "/api/runner/tasks/{id}/pushes/{push}"
	// PathPushToken: POST (empty body) → PushToken. Only while the push is
	// running; the token goes only into the push Job's Secret.
	PathPushToken = "/api/runner/tasks/{id}/pushes/{push}/token"
	// PathWork: POST WorkReport → 204. The agent workspace's HEAD and
	// changed files, after each turn.
	PathWork = "/api/runner/tasks/{id}/work"
)

// Push states. The API sets queued; the runner sets running, done and
// failed. A done or failed push leaves Task.Push.
const (
	PushQueued  = "queued"
	PushRunning = "running"
	PushDone    = "done"
	PushFailed  = "failed"
)

// Reasons a push failed, so the dashboard can say what to do.
const (
	PushRejected   = "rejected"   // the branch on GitHub moved on; never forced
	PushPermission = "permission" // the App lacks write access, or the token was refused
	PushWorkflow   = "workflow"   // the work changes .github/workflows; Detail names the files
	PushEmpty      = "empty"      // nothing changed since the base commit
	PushError      = "error"      // anything else; Detail says what
)

// PushRequest asks the runner to push the task's work to Branch.
type PushRequest struct {
	ID     int64  `json:"id"`
	Status string `json:"status"` // PushQueued | PushRunning (a runner restart re-runs it)
	// Branch is the target, refs/heads/<Branch> on the task's Repo; ValidBranch.
	Branch string `json:"branch"`
	// BaseCommit is the task's Commit: the pushed history starts there.
	BaseCommit string `json:"base_commit"`
	// NewBranch: nothing of the task was pushed yet, so Branch must not
	// exist on the remote (security §4): the push Job never moves a branch
	// shiplog did not make.
	NewBranch bool `json:"new_branch"`
}

// PushToken is a short-lived token that can write only the task's repo.
// It never enters the agent's container, a log, an event or the disk.
type PushToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	// Username goes with Token in HTTP basic auth ("x-access-token").
	Username string `json:"username"`
	// Remote is the repo's HTTPS git URL, e.g. https://github.com/o/r.git.
	Remote string `json:"remote"`
	// RevokeURL, when set, revokes Token with DELETE and the token itself
	// as bearer; the push Job calls it when it ends.
	RevokeURL string `json:"revoke_url"`
}

// PushReport moves a push on. Running is sent before the bundle is made;
// done or failed end it. A report for a push that already ended is
// ignored (204).
type PushReport struct {
	Status string `json:"status"` // PushRunning | PushDone | PushFailed
	Reason string `json:"reason"` // with failed: one of the Push* reasons
	Detail string `json:"detail"` // with failed: at most 2000 characters, redacted
	// With done: Head is the commit now at refs/heads/<Branch>, WorkHead
	// the workspace HEAD it was made from (both 40 hex).
	Head     string `json:"head"`
	WorkHead string `json:"work_head"`
}

// WorkReport is the agent workspace after a turn: HEAD after the runner
// committed what was left, and the files changed since the base commit.
type WorkReport struct {
	Head      string       `json:"head"`      // 40 hex
	Changes   []FileChange `json:"changes"`   // sorted by Path, at most MaxChanges; never null
	Truncated bool         `json:"truncated"` // more files changed than listed
}

// FileChange is one line of git diff --numstat.
type FileChange struct {
	Path    string `json:"path"` // relative, at most 1000 characters
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary"` // Added and Removed are 0
}

// MaxChanges bounds WorkReport.Changes.
const MaxChanges = 1000

// MaxBranch bounds a branch name.
const MaxBranch = 200

var branchRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// ValidBranch reports whether b is a branch name shiplog pushes to: a
// subset of git check-ref-format with no "..", "//", "@{", trailing "/" or
// ".", no component starting with "." or ending with ".lock".
func ValidBranch(b string) bool {
	if len(b) > MaxBranch || !branchRe.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, "//") ||
		strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".") {
		return false
	}
	for _, part := range strings.Split(b, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// ValidPushReport checks a report's fields that need no database.
func ValidPushReport(r PushReport) bool {
	switch r.Status {
	case PushRunning:
		return r.Reason == "" && r.Head == "" && r.WorkHead == ""
	case PushDone:
		return r.Reason == "" && commitRe.MatchString(r.Head) && commitRe.MatchString(r.WorkHead)
	case PushFailed:
		switch r.Reason {
		case PushRejected, PushPermission, PushWorkflow, PushEmpty, PushError:
			return len(r.Detail) <= 2000 && r.Head == "" && r.WorkHead == ""
		}
	}
	return false
}

// ValidWorkReport checks a work report.
func ValidWorkReport(r WorkReport) bool {
	if !commitRe.MatchString(r.Head) || r.Changes == nil || len(r.Changes) > MaxChanges {
		return false
	}
	for i, c := range r.Changes {
		if c.Path == "" || len(c.Path) > 1000 || strings.HasPrefix(c.Path, "/") || c.Added < 0 || c.Removed < 0 ||
			(c.Binary && (c.Added != 0 || c.Removed != 0)) || (i > 0 && r.Changes[i-1].Path >= c.Path) {
			return false
		}
	}
	return true
}

var commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
