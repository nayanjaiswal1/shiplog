// Package data makes each task's own data on the shared servers: a
// Postgres database and login copied from a per-project template, and a
// MinIO bucket and login. Every name carries the runner's instance, so the
// runner deletes only what has both a task record and its mark.
//
// Contract: openspec/changes/m1b/contracts.md. Change it there first.
package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/config"
)

// TemplateMaxIdle is how long an unused template is kept before the runner
// drops it.
const TemplateMaxIdle = 7 * 24 * time.Hour

// TemplateBuildMaxAge is how long an unfinished template may exist before
// the runner treats it as abandoned. It is well above the 20-minute timeout
// of the template Job.
const TemplateBuildMaxAge = time.Hour

// Shared reports whether a task's prepared archive and database template
// may be shared with other tasks: only when the task runs the project's
// base branch (security.md, "Poisoned cache"). Any other ref gets its own,
// built without prepare.secrets.
func Shared(ref, baseBranch string) bool { return baseBranch != "" && ref == baseBranch }

// taskHex is the task id without dashes (32 hex characters).
func taskHex(taskID string) string { return strings.ReplaceAll(taskID, "-", "") }

// TaskDatabase is the name of the task's database and its login:
// "sl_<instance>_<task hex>".
func TaskDatabase(instance, taskID string) string { return "sl_" + instance + "_" + taskHex(taskID) }

// TaskBucket is the task's bucket and its bucket policy:
// "sl-<instance>-<task hex>".
func TaskBucket(instance, taskID string) string { return "sl-" + instance + "-" + taskHex(taskID) }

// TaskAccessKey is the task's MinIO login: "sl<instance><first 10 task hex>",
// 20 characters, the most every MinIO release accepts.
func TaskAccessKey(instance, taskID string) string { return "sl" + instance + taskHex(taskID)[:10] }

// TaskSecretKey cuts a derived value (runnerapi.Derive, 64 hex) to the task's
// MinIO secret key: 40 characters, the most MinIO accepts (160 bits).
func TaskSecretKey(derived string) string { return derived[:40] }

// TemplateName is the template database and its login for a TemplateKey:
// "sl_<instance>_t_<first 20 hex of the key>".
func TemplateName(instance, key string) string { return "sl_" + instance + "_t_" + key[:20] }

// TaskIDFromHex turns 32 hex characters back into a task id.
func TaskIDFromHex(h string) string {
	if len(h) != 32 {
		return ""
	}
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// PrepareInput is everything that changes what prepare produces. Watched
// maps each file under Prepare.Watch, as found in the code archive, to the
// sha256 (hex) of its content. Commit is set only when Prepare.Watch is
// empty. TaskID is set when the ref is not Shared, so no other task reuses
// the result; Secrets is then empty, because none are given.
type PrepareInput struct {
	ProjectID string   `json:"project"`
	Repo      string   `json:"repo"`
	Ref       string   `json:"ref"` // caches are not shared between branches
	TaskID    string   `json:"task"`
	Image     string   `json:"image"`
	Run       []string `json:"run"`
	Secrets   []string `json:"secrets"`
	// PrivateRepos is left out when empty, so older keys stay the same.
	PrivateRepos []string          `json:"private_repos,omitempty"`
	Commit       string            `json:"commit"`
	Watched      map[string]string `json:"watched"`
}

// TemplateInput is everything that changes a database template. Commit is
// set only when Postgres.Watch is empty. TaskID is set when the ref is not
// Shared, so no other task copies the template.
type TemplateInput struct {
	ProjectID  string            `json:"project"`
	Repo       string            `json:"repo"`
	Ref        string            `json:"ref"`
	TaskID     string            `json:"task"`
	PrepareKey string            `json:"prepare"` // "" without prepare
	Postgres   config.Postgres   `json:"postgres"`
	Commit     string            `json:"commit"`
	Watched    map[string]string `json:"watched"`
}

// PrepareKey identifies a project image: 64 hex.
func PrepareKey(in PrepareInput) string { return key(in) }

// TemplateKey identifies a database template: 64 hex.
func TemplateKey(in TemplateInput) string { return key(in) }

// key hashes v's JSON; encoding/json sorts map keys, so it is stable.
func key(v any) string {
	b, _ := json.Marshal(v) // strings, ints and maps of strings always encode
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Template is a template database found on the server.
type Template struct {
	Name  string
	Ready bool // FinishTemplate ran
	// LastUsed is the time in the template's comment: when BeginTemplate
	// started it ("building"), or the last FinishTemplate or EnsureTask that
	// copied it ("ready"). Zero when there is no comment yet.
	LastUsed time.Time
}

// Stale reports whether repair may drop the template: a ready one unused
// for TemplateMaxIdle, or an unfinished one older than TemplateBuildMaxAge
// (its build died). Repair also skips templates whose build this runner is
// running, which covers the moment before BeginTemplate writes its comment.
func (t Template) Stale(now time.Time) bool {
	if t.Ready {
		return now.Sub(t.LastUsed) > TemplateMaxIdle
	}
	return now.Sub(t.LastUsed) > TemplateBuildMaxAge
}

// Postgres manages databases on the shared Postgres server, as its
// administrator. Every method is safe to repeat; "already gone" is success.
type Postgres interface {
	// Check runs at runner start: the login is a superuser, PUBLIC cannot
	// connect to the server's own databases (postgres, template1; revoked
	// here). It returns the server's major version.
	Check(ctx context.Context) (major int, err error)
	// TemplateReady reports whether the template exists and is finished.
	TemplateReady(ctx context.Context, name string) (bool, error)
	// BeginTemplate drops a half-made template of that name, then creates
	// the database (owned by the administrator, no PUBLIC connect, comment
	// "shiplog-template building <unix seconds>"), its login with a new
	// random password and the given extensions. It returns
	// what the migrate and seed Job connects with.
	BeginTemplate(ctx context.Context, name string, extensions []string) (config.PostgresValues, error)
	// FinishTemplate ends the login's connections, removes its password,
	// closes the database to connections and marks it ready.
	FinishTemplate(ctx context.Context, name string) error
	// EnsureTask creates or completes the task's login (password given,
	// CONNECTION LIMIT 40) and its database copied from the ready template,
	// owned by that login, with PUBLIC connect revoked. The template is
	// needed only when the database does not exist yet.
	EnsureTask(ctx context.Context, instance, taskID, template, password string) (config.PostgresValues, error)
	// HasTask reports whether the task's database exists, so a task with
	// its own template does not build it again.
	HasTask(ctx context.Context, instance, taskID string) (bool, error)
	// DeleteTask drops the task's database WITH (FORCE), then its login.
	DeleteTask(ctx context.Context, instance, taskID string) error
	// List returns the task ids that still have a database or login, and
	// the templates, of this instance.
	List(ctx context.Context, instance string) (taskIDs []string, templates []Template, err error)
	// DropTemplate drops a template database and its login.
	DropTemplate(ctx context.Context, name string) error
	// Extensions lists the extensions the server can install, sorted by
	// name in byte order (milestone 3: plan.Data checks a config's
	// extensions against them).
	Extensions(ctx context.Context) ([]string, error)
}

// MinIO manages buckets and logins on the shared MinIO server, as its
// administrator. Every method is safe to repeat; "already gone" is success.
type MinIO interface {
	// Check runs at runner start: the admin login works.
	Check(ctx context.Context) error
	// EnsureTask creates the task's bucket, a policy for it and "<bucket>-…" only,
	// and the task's login (secret given) with that policy. seeded is true
	// once MarkSeeded ran for the bucket, so seed files are copied until
	// one copy completes, whatever failed or restarted in between.
	EnsureTask(ctx context.Context, instance, taskID, secretKey string) (v config.MinIOValues, seeded bool, err error)
	// Put writes one object into a task bucket.
	Put(ctx context.Context, bucket, object string, r io.Reader, size int64) error
	// MarkSeeded records on a task bucket (a bucket tag, not an object)
	// that its seed is complete.
	MarkSeeded(ctx context.Context, bucket string) error
	// DeleteTask empties and removes those buckets, then the login and policy.
	DeleteTask(ctx context.Context, instance, taskID string) error
	// List returns the task ids of this instance that still have a bucket,
	// and the access keys of this instance's logins (which carry only the
	// first 10 hex of a task id).
	List(ctx context.Context, instance string) (taskIDs, accessKeys []string, err error)
}
