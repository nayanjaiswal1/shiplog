// Package runnerapi is the wire contract between the shiplog API and
// shiplog-runner. The runner always calls the API; the API never calls the
// runner. Both sides import these types, so they cannot drift.
//
// Every request carries "Authorization: Bearer <runner token>" and the
// header VersionHeader. The API answers 426 when the major versions differ.
package runnerapi

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Major is the protocol's major version. Bump it on any breaking change.
const Major = "1"

// VersionHeader carries Major on every runner request.
const VersionHeader = "X-Shiplog-Runner-Protocol"

// TokenPrefix starts every runner token, so a leaked one is recognisable.
const TokenPrefix = "slr_"

// PollWait is the longest the API holds a poll open.
const PollWait = 25 * time.Second

// Paths, relative to the API's base URL.
const (
	PathPoll  = "/api/runner/poll"             // POST PollRequest → PollResponse
	PathState = "/api/runner/tasks/{id}/state" // POST StateReport → 204
	PathCode  = "/api/runner/tasks/{id}/code"  // GET → application/gzip tar of the task's commit
	// PathSecrets: POST SecretsRequest → SecretsResponse (milestone 1b).
	PathSecrets = "/api/runner/tasks/{id}/secrets"
	// PathRepoTokens: POST RepoTokensRequest → RepoTokens.
	PathRepoTokens = "/api/runner/tasks/{id}/repo-tokens"
)

// Desired states, set by users through the API.
const (
	DesiredRunning = "running"
	DesiredDeleted = "deleted"
)

// Task states. The API sets queued; the runner sets the rest.
const (
	StateQueued        = "queued"         // waiting for a runner
	StatePreparing     = "preparing"      // runner fetches code and reads the config
	StateNeedsApproval = "needs_approval" // config found but its hash is not approved
	StateStarting      = "starting"       // namespace made, services not all ready
	StateReady         = "ready"          // every service ready; link works
	StateFailed        = "failed"         // detail says why; retried after a change
	StateDeleting      = "deleting"       // namespace is being removed
	StateClosed        = "closed"         // nothing left in the cluster; final
)

// ValidRunnerState reports whether a runner may report s.
func ValidRunnerState(s string) bool {
	switch s {
	case StatePreparing, StateNeedsApproval, StateStarting, StateReady, StateAsleep, StateFailed, StateDeleting, StateClosed:
		return true
	}
	return false
}

// MaxRunnerTasks bounds PollRequest.MaxTasks; the API answers 400 above it.
const MaxRunnerTasks = 100

// PollRequest is sent by the runner every time it asks for work.
type PollRequest struct {
	RunnerVersion string `json:"runner_version"`
	// PreviewURL is the link template with "{host}", e.g.
	// "https://{host}.preview.example.com".
	PreviewURL string `json:"preview_url"`
	// MaxTasks is how many unclosed tasks this runner accepts; 0 = none new,
	// at most MaxRunnerTasks.
	MaxTasks int `json:"max_tasks"`
	// Since is the largest Generation the runner has seen; the API answers at
	// once when any of the runner's tasks has a larger one, else waits up to
	// PollWait. 0 answers at once.
	Since int64 `json:"since"`
	// Milestone 3. MaxMemoryMiB is the memory all its tasks may use
	// together and TaskMemoryMiB the most one task may use; 0 = no limit.
	MaxMemoryMiB  int     `json:"max_memory_mib"`
	TaskMemoryMiB int     `json:"task_memory_mib"`
	Servers       Servers `json:"servers"`
	// Leftovers is the last repair pass's list, at most MaxLeftovers; it
	// replaces the stored one. Never nil.
	Leftovers []Leftover `json:"leftovers"`
	// Milestone 6. Cache is what the runner keeps to start tasks fast;
	// it replaces the stored one (ValidCacheReport, 400 otherwise).
	Cache CacheReport `json:"cache"`
	// Milestone 7. Checks is the runner's first-run checks (ValidChecks,
	// 400 otherwise); it replaces the stored ones.
	Checks Checks `json:"checks"`
}

// PollResponse lists every task assigned to the runner that is not closed,
// including ones claimed by this poll. A task missing from the list is not
// the runner's (any more) and must not be touched.
type PollResponse struct {
	Instance string `json:"instance"`
	Tasks    []Task `json:"tasks"`
	// Pool lists the projects to keep waiting workspaces for (milestone
	// 6), at most MaxPoolTargets; never nil.
	Pool []PoolTarget `json:"pool"`
}

// Task is what the runner needs to make the cluster match the API.
type Task struct {
	ID         string `json:"id"`
	Number     int64  `json:"number"`
	Generation int64  `json:"generation"`
	Desired    string `json:"desired"`
	State      string `json:"state"`
	Repo       string `json:"repo"`   // owner/name, lower case
	Ref        string `json:"ref"`    // branch or tag the task was started from
	Commit     string `json:"commit"` // 40 hex
	// Project is the project's id; "" once the project was deleted (the
	// task can then only be deleted). It keys the project image and the
	// database template, so tasks of one project on its base branch share
	// them.
	Project string `json:"project"`
	// BaseBranch is the default branch of the task's repo ("" when not
	// known). Only tasks on it share prepared archives and database
	// templates, and only they get prepare.secrets.
	BaseBranch string `json:"base_branch"`
	// PreviewHost is the first DNS label of the preview link.
	PreviewHost string `json:"preview_host"`
	// PreviewKey (base64, 32 bytes) signs preview tickets and derives the
	// task's ${random.*} values and code-download secret.
	PreviewKey string `json:"preview_key"`
	// ApprovedConfigs are the sha256 hashes of preview.yml bodies approved
	// for the task's project.
	ApprovedConfigs []string `json:"approved_configs"`
	// Agent is the task's coding agent (milestone 2); nil when the task is a
	// preview without one.
	Agent *AgentTask `json:"agent"`
	// Milestone 3. Kind is KindTask or KindBackend; Settings are final.
	Kind     string   `json:"kind"`
	Settings Settings `json:"settings"`
	// BackendID is, for a UI-only task, its project's shared backend: a
	// KindBackend task in the same poll answer. "" otherwise.
	BackendID string `json:"backend_id"`
	// Milestone 5 (openspec/changes/m5/contracts.md). Push is the task's
	// queued or running push request; nil when none. Fork is true for the
	// preview of a fork PR (KindPR): the runner asks for no secrets and
	// gives every ${secrets.*} the empty value.
	Push *PushRequest `json:"push"`
	Fork bool         `json:"fork"`
	// Milestone 6. Namespace is the one the runner reported for the task
	// (an adopted waiting workspace); "" = runtime.Namespace(instance, ID).
	Namespace string `json:"namespace"`
	// Release: the task failed before it was ever ready. The runner removes
	// what it made for it and reports StateReport.ReleasedGen, which takes
	// the task off the runner and frees its slot.
	Release bool `json:"release"`
}

// StateReport is sent by the runner whenever a task's state changes or it
// has events. The API ignores reports for tasks not assigned to the runner.
type StateReport struct {
	State  string `json:"state"`
	Detail string `json:"detail"` // shown to the user; at most 2000 characters
	// Config is set with StateNeedsApproval (and may be with others): the
	// preview.yml found at the commit, so an admin can read and approve it.
	Config *Config `json:"config,omitempty"`
	Events []Event `json:"events"`
	// Milestone 3. Choices is the task's data plan once made (nil =
	// unchanged, at most MaxChoices); DiskUsedMiB the last measured size of
	// its code volume (nil = unchanged).
	Choices     []Choice `json:"choices,omitempty"`
	DiskUsedMiB *int     `json:"disk_used_mib,omitempty"`
	// Milestone 6. Namespace, when set, is the namespace that now holds
	// the task (a waiting workspace it took; ValidNamespace). The API
	// stores it only while the task's stored one is "" or the same, and
	// only before the task's first StateStarting (400 otherwise).
	Namespace string `json:"namespace,omitempty"`
	// ReleasedGen, with StateFailed, is the generation of a Release task
	// whose namespace and data are gone (0 = not released). A task changed
	// since then goes back to the queue at once.
	ReleasedGen int64 `json:"released_gen,omitempty"`
}

// Config is a preview.yml body and its sha256 (hex).
type Config struct {
	SHA256 string `json:"sha256"`
	Body   string `json:"body"`
}

// Event is one line for the task's timeline.
type Event struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"` // info | warn | error
	Message string    `json:"message"`
}

// MaxEvents bounds Events in one StateReport.
const MaxEvents = 100

// Ticket query parameter and cookie used by the preview proxy. The API mints
// a ticket (see Ticket); the proxy checks it and sets the cookie.
const (
	TicketPath  = "/__shiplog/open"
	TicketParam = "t"
	CookieName  = "__shiplog_preview"
	TicketTTL   = 60 * time.Second
	CookieTTL   = 12 * time.Hour
)

var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidHost reports whether h is a valid preview host label.
func ValidHost(h string) bool { return hostRe.MatchString(h) }

// MaxPreviewURL bounds a preview URL template.
const MaxPreviewURL = 500

// ErrPreviewURL explains what a preview URL template must look like.
var ErrPreviewURL = errors.New("preview_url must be an http(s) URL whose host starts with {host}., such as https://{host}.preview.example.com, " +
	"with {host} nowhere else, no user info, query or fragment, and at most 500 characters")

// CheckPreviewURL checks a runner's preview URL template. The proxy routes
// by the first DNS label of the Host, so {host} must be exactly that label.
func CheckPreviewURL(tmpl string) error {
	if len(tmpl) > MaxPreviewURL || strings.Count(tmpl, "{host}") != 1 {
		return ErrPreviewURL
	}
	u, err := url.Parse(strings.Replace(tmpl, "{host}", "host", 1))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		u.Opaque != "" || !strings.HasPrefix(u.Host, "host.") || len(u.Hostname()) <= len("host.") {
		return ErrPreviewURL
	}
	return nil
}

// SecretsRequest asks for the project secrets a task's approved preview.yml
// names. The API answers 409 unless ConfigSHA256 is approved for the task's
// project and the task is desired running and not closed, and 400 when a
// name is not one the config names (prepare.secrets or ${secrets.NAME}).
type SecretsRequest struct {
	ConfigSHA256 string   `json:"config_sha256"`
	Names        []string `json:"names"` // 1..MaxSecrets, each ValidSecretName
}

// SecretsResponse holds the values found; Missing lists requested names the
// project has no value for, sorted. Values is never null.
type SecretsResponse struct {
	Values  map[string]string `json:"values"`
	Missing []string          `json:"missing"`
}

// RepoTokensRequest asks for read-only tokens for the repos in the approved
// config's prepare.private_repos. The API answers 409 as for SecretsRequest,
// and when shiplog's GitHub App cannot read one of them (the message names it).
type RepoTokensRequest struct {
	ConfigSHA256 string `json:"config_sha256"`
}

// RepoTokens holds one token per repo, in the config's order; never null.
type RepoTokens struct {
	Tokens []RepoToken `json:"tokens"`
}

// RepoToken can only read Repo, for at most an hour. The runner gives it to
// the prepare Job of a base-branch preview only, in its environment.
type RepoToken struct {
	Repo string `json:"repo"` // as spelled in the config
	CloneToken
}

// Bounds of project secrets, shared by the user API and the runner.
const (
	MaxSecrets     = 100      // per project
	MaxSecretValue = 16 << 10 // bytes
)

var secretNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,99}$`)

// ValidSecretName reports whether n is a valid project secret name.
func ValidSecretName(n string) bool { return secretNameRe.MatchString(n) }
