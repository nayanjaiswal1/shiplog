package runnerapi

import "time"

// Milestone 3: many tasks and data choices. Contract:
// openspec/changes/m3/contracts.md. Change it there first.

// Paths of milestone 3.
const (
	// PathResources: POST ResourcesReport → 204. The cleanup ledger: what
	// the runner is about to create, has created, is deleting and deleted.
	PathResources = "/api/runner/tasks/{id}/resources"
	// PathGrow: POST GrowRequest → 204. A UI-only task's agent changed a
	// file outside types.ui; the API makes the task full stack.
	PathGrow = "/api/runner/tasks/{id}/grow"
)

// Task kinds.
const (
	KindTask    = "task"    // a user's task
	KindBackend = "backend" // a project's shared backend for UI-only tasks (design §7.7)
)

// Task types (Settings.Type).
const (
	TypeFull = "full" // own frontend, backend and data
	TypeUI   = "ui"   // own UI services; backend and data from the shared backend
)

// Data choices a user may set per service (DataSettings).
const (
	DataAuto      = "auto"      // the rules of plan.Data decide
	DataShared    = "shared"    // a new database or bucket on the runner's shared server
	DataContainer = "container" // a new container in the task's namespace
)

// Settings are a task's final settings: built-in defaults, then each layer
// (project default, template, the task's own changes), merged by plan.Merge.
// Stored on the task and sent to its runner.
type Settings struct {
	Type string       `json:"type"` // TypeFull | TypeUI
	Data DataSettings `json:"data"`
	// Env are extra environment values for every service of the config
	// (not data containers or the agent), set after the config's own env.
	// Literal: no ${...} is expanded. Never nil.
	Env       map[string]string `json:"env"`
	MemoryMiB int               `json:"memory_mib"` // the task's namespace memory
	DiskMiB   int               `json:"disk_mib"`   // the task's code volume

	// Milestone 4 (openspec/changes/m4/contracts.md). Stored rows from
	// before it lack these; Normalize fills the lists.
	Agent string `json:"agent"` // coding agent of the task's messages, e.g. "claude"
	Model string `json:"model"` // default model of its messages; "" = the CLI's
	// Rules are extra instructions, from every layer in order; the runner
	// appends them to the agent's system note on every turn. Never nil.
	Rules []string `json:"rules"`
	// PromptBefore and PromptAfter wrap the first prompt (the API joins
	// them when it creates the task); the runner ignores them.
	PromptBefore string `json:"prompt_before"`
	PromptAfter  string `json:"prompt_after"`
	// Labels a runner must all have to claim the task; sorted, never nil.
	Labels []string `json:"labels"`

	// Milestone 6 (openspec/changes/m6/contracts.md). IdleMinutes is how
	// long the preview may go without a visit before it sleeps,
	// MinIdleMinutes..MaxIdleMinutes; 0 (stored before milestone 6) means
	// DefaultIdleMinutes.
	IdleMinutes int `json:"idle_minutes"`
}

// Normalize makes nil lists and maps empty, so the JSON shows [] and {}
// for settings stored before a field existed.
func (s *Settings) Normalize() {
	if s.Env == nil {
		s.Env = map[string]string{}
	}
	if s.Rules == nil {
		s.Rules = []string{}
	}
	if s.Labels == nil {
		s.Labels = []string{}
	}
}

// DataSettings are the user's data choices: DataAuto, DataShared or
// DataContainer. Redis takes DataAuto or DataContainer only.
type DataSettings struct {
	Postgres string `json:"postgres"`
	Redis    string `json:"redis"`
	MinIO    string `json:"minio"`
}

// Choice is one decision of plan.Data, with its reason, as the dashboard
// shows it ("Postgres  new database on the shared server  version 16 and
// all 5 extensions available").
type Choice struct {
	Service string `json:"service"` // ChoicePostgres | ChoiceRedis | ChoiceMinIO | ChoiceBackend
	Mode    string `json:"mode"`    // ModeShared | ModeContainer | ModeOwn | ModeBackend
	Reason  string `json:"reason"`
}

// Choice services.
const (
	ChoicePostgres = "postgres"
	ChoiceRedis    = "redis"
	ChoiceMinIO    = "minio"
	ChoiceBackend  = "backend"
)

// Choice modes.
const (
	// ModeShared: data on the runner's shared server (new database and login,
	// or new bucket and login); for ChoiceBackend, the project's shared
	// backend from the base branch.
	ModeShared    = "shared"
	ModeContainer = "container" // a new container in the task's namespace
	ModeOwn       = "own"       // ChoiceBackend only: the task runs its own backend
	ModeBackend   = "backend"   // data of the shared backend (UI-only tasks)
)

// MaxChoices bounds StateReport.Choices.
const MaxChoices = 10

// Servers are the shared data servers a runner has, sent on every poll so
// the API can resolve data choices before a task starts.
type Servers struct {
	PostgresMajor      int      `json:"postgres_major"`      // 0: no shared Postgres
	PostgresExtensions []string `json:"postgres_extensions"` // available on it, sorted; never nil
	MinIO              bool     `json:"minio"`
}

// Leftover is something with this runner's mark that no task record
// explains: shown to the user, never deleted (design §13).
type Leftover struct {
	Kind   string `json:"kind"`    // ResourceNamespace | ResourceDatabase | ResourceBucket | ResourceLogin
	Name   string `json:"name"`    // exact name, so a person can remove it by hand
	TaskID string `json:"task_id"` // from its mark; "" when the mark holds only part of it
}

// MaxLeftovers bounds PollRequest.Leftovers; the runner sends the first
// ones sorted by kind and name.
const MaxLeftovers = 100

// Resource kinds of the cleanup ledger.
const (
	ResourceNamespace = "namespace" // sl-<instance>-<task hex>; its pods, volume and containers go with it
	ResourceDatabase  = "database"  // database and its login, both sl_<instance>_<task hex>
	ResourceBucket    = "bucket"    // sl-<instance>-<task hex> and its policy
	ResourceLogin     = "login"     // a MinIO login, sl<instance><10 task hex>
)

// Resource states, in order. "Record before create": creating is recorded
// (locally, then with the API) before the thing is made.
const (
	ResourceCreating = "creating"
	ResourceCreated  = "created"
	ResourceDeleting = "deleting"
	ResourceDeleted  = "deleted"
)

// FailedAttempts is how many failed attempts of one step make the
// dashboard show the resource as stuck, with its exact name.
const FailedAttempts = 5

// Resource is one ledger entry of a task.
type Resource struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"` // at most 200 characters
	State string `json:"state"`
	// Shared is true on a shared server, false inside the task's namespace
	// (a data container) or for the namespace itself.
	Shared   bool      `json:"shared"`
	Attempts int       `json:"attempts"` // failed attempts of the current step; 0 after a success
	Error    string    `json:"error"`    // last error, redacted, at most 2000 characters
	At       time.Time `json:"at"`       // when the runner recorded it; an older report than the stored one is ignored
}

// ResourcesReport sends ledger entries, oldest first, at most MaxResources.
type ResourcesReport struct {
	Resources []Resource `json:"resources"`
}

// MaxResources bounds ResourcesReport.Resources.
const MaxResources = 50

// GrowRequest reports the first file a UI-only task's agent changed outside
// the config's types.ui. Repeating it, or sending it for a task already
// full stack, is harmless (204).
type GrowRequest struct {
	Path string `json:"path"` // relative to the repo root, 1..1000 characters
}
