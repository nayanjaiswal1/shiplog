package runnerapi

import (
	"regexp"
	"time"
)

// Milestone 6: fast start, sleep and Codex. Contract:
// openspec/changes/m6/contracts.md. Change it there first. Only additions:
// an older runner ignores them, so Major stays "1".

// StateAsleep: the preview's services are scaled to zero after its idle
// time; volume and data stay, a visit to the link wakes it (design §7.6).
// The runner reports it from StateReady; while waking it reports it again
// with Detail WakingDetail, then StateReady once the services are ready.
// A wake is not a new start: no PR comment edit, no "starting" state.
const StateAsleep = "asleep"

// WakingDetail is StateAsleep's detail while the services start again.
const WakingDetail = "Waking up"

// Idle time of Settings.IdleMinutes.
const (
	DefaultIdleMinutes = 30 // a task stored before milestone 6 (IdleMinutes 0) sleeps after this
	MinIdleMinutes     = 5
	MaxIdleMinutes     = 1440
)

// AskDeleteAfter is how long a task sleeps before the dashboard asks its
// owner whether to delete it. Nothing is deleted automatically.
const AskDeleteAfter = 14 * 24 * time.Hour

// PathCloneToken: POST CloneTokenRequest → CloneToken. A read-only token
// for one repo of a project the runner serves, for its bare repo cache.
// 409 with code "no_app" when the workspace has no GitHub App installation
// (the runner then downloads PathCode as before).
const PathCloneToken = "/api/runner/clone-token"

// CloneTokenRequest names the repo. The API answers 404 unless the project
// is one the runner may serve (its workspace, or an install runner's
// allowed workspaces) and holds Repo.
type CloneTokenRequest struct {
	Project string `json:"project"` // project id
	Repo    string `json:"repo"`    // owner/name, lower case
}

// CloneToken can only read the one repo, for at most an hour. The runner
// keeps it in memory for one fetch and hands it to git only through the
// environment (GIT_CONFIG_COUNT/KEY/VALUE http.extraHeader), never in
// argv, a file, a log or any task container.
type CloneToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Username  string    `json:"username"` // basic auth user, "x-access-token"
	Remote    string    `json:"remote"`   // https://github.com/o/r.git
}

// PoolTarget is a project the runner keeps waiting workspaces for: one the
// runner ran a task of in the last 24 hours (design §7.5). Sent in
// PollResponse.Pool, at most MaxPoolTargets, newest use first.
type PoolTarget struct {
	Project    string `json:"project"`
	Repo       string `json:"repo"`
	BaseBranch string `json:"base_branch"`
	// ApprovedConfigs as in Task: a workspace is made only when the
	// preview.yml at the base branch's head has one of these hashes.
	ApprovedConfigs []string `json:"approved_configs"`
	// Settings are the built-in defaults merged with the project's default
	// template (no task layer): they size the workspace. Only a task whose
	// final DiskMiB equals Settings.DiskMiB may take it.
	Settings Settings `json:"settings"`
}

// MaxPoolTargets bounds PollResponse.Pool.
const MaxPoolTargets = 20

// CacheReport is what the runner keeps to start tasks fast, sent on every
// poll; it replaces the stored one. Lists are never nil.
type CacheReport struct {
	Images []ProjectImage  `json:"images"` // at most MaxCacheItems
	Pool   []PoolWorkspace `json:"pool"`   // at most MaxCacheItems
}

// MaxCacheItems bounds each list of a CacheReport.
const MaxCacheItems = 50

// ProjectImage is a kept result of prepare that tasks of the project's
// base branch share (the "project image" of design §7.5).
type ProjectImage struct {
	Project string    `json:"project"`
	Key     string    `json:"key"` // first 12 hex characters of the prepare key
	BuiltAt time.Time `json:"built_at"`
	SizeMiB int       `json:"size_mib"`
	// Rebuilding: older than the runner's SHIPLOG_IMAGE_MAX_AGE and a new
	// one is being built; tasks keep using this one until it works.
	Rebuilding bool `json:"rebuilding"`
}

// PoolWorkspace is one waiting workspace: a namespace with its code volume
// filled at Commit and the agent pod started. It holds no secret, key,
// login or task data.
type PoolWorkspace struct {
	Project string `json:"project"`
	Commit  string `json:"commit"` // 40 hex
	Ready   bool   `json:"ready"`
}

// ValidCacheReport checks the bounds and values of a report.
func ValidCacheReport(c CacheReport) bool {
	if c.Images == nil || c.Pool == nil || len(c.Images) > MaxCacheItems || len(c.Pool) > MaxCacheItems {
		return false
	}
	for _, i := range c.Images {
		if !uuidRe.MatchString(i.Project) || !keyRe.MatchString(i.Key) || i.SizeMiB < 0 || i.BuiltAt.IsZero() {
			return false
		}
	}
	for _, p := range c.Pool {
		if !uuidRe.MatchString(p.Project) || !commitRe.MatchString(p.Commit) {
			return false
		}
	}
	return true
}

var (
	uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	keyRe  = regexp.MustCompile(`^[0-9a-f]{12}$`)
	nsRe   = regexp.MustCompile(`^sl-[a-z0-9]([a-z0-9-]{0,58}[a-z0-9])?$`)
)

// ValidNamespace reports whether n may be stored as a task's namespace
// (StateReport.Namespace): "sl-" and a DNS label of at most 63 characters.
func ValidNamespace(n string) bool { return nsRe.MatchString(n) }
