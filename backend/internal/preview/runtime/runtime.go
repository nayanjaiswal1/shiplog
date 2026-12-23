// Package runtime is where a task's containers run. The only implementation
// today is kubernetes (one namespace per task); a Docker one would pass the
// same contract test. Nothing outside this package knows which is used.
package runtime

import (
	"context"
	"io"
)

// Labels on every object the runner makes. Cleanup deletes only what has
// both a record in the API and these labels.
const (
	LabelManagedBy = "app.kubernetes.io/managed-by" // value ManagedBy
	LabelInstance  = "shiplog.dev/instance"
	LabelTask      = "shiplog.dev/task"    // task id
	LabelService   = "shiplog.dev/service" // service name
	ManagedBy      = "shiplog-runner"
)

// Spec is everything needed to run one task. Ensure makes the cluster match
// it and may be called again with the same Spec at any time.
type Spec struct {
	Instance  string // runner instance; namespaces start with "sl-<instance>-"
	TaskID    string
	Namespace string // from Namespace(instance, taskID)
	// CodeURL is fetched by each pod's first container and unpacked (gzip
	// tar, one top-level folder stripped) into /code. Reachable only from
	// inside the cluster.
	CodeURL string
	// PreparedURL, when set, is a gzip tar with top folders "code/" and
	// "home/" (the kept result of prepare). Every pod except a Job with
	// UploadURL unpacks it into /code and $HOME before the code itself.
	PreparedURL string
	// CodeVersion, when set, names the code CodeURL serves now (a PR
	// preview's commit). A code volume that holds another version is
	// emptied and filled again in place, by the next pods to start; a
	// change restarts the pods. "" keeps what the volume holds for ever
	// (an agent's work lives there).
	CodeVersion string
	Services    []Service
	// Jobs run once each, before or beside the services. A Job is created
	// once by name and never changed; Ensure deletes this task's Jobs (and
	// their Secrets) that are not in the list.
	Jobs   []Job
	Limits Limits
}

// Service is one long-running process of the preview.
type Service struct {
	Name  string // DNS label, unique in the task
	Image string
	Run   string // shell command, run with sh -c in Dir
	Dir   string // relative to /code; "" is the repo root
	// Port 0 (milestone 2, the agent): no Service object and no probes; the
	// service is ready once its container runs.
	Port      int
	ReadyPath string            // HTTP path for readiness; "" means TCP port open
	ReadySecs int               // how long a start may take before it fails
	Env       map[string]string // final values, no ${...} left
	MemoryMiB int
	// NoCode skips the code and prepared downloads and their volumes, for
	// data containers such as the task's Redis.
	NoCode bool
	// PersistentHome keeps $HOME on the task's code volume, so it survives
	// pod restarts (the agent's CLI sessions live there).
	PersistentHome bool
}

// Job is a command that runs to completion in the task's namespace: the
// project's prepare, or the migrate and seed of a database template.
type Job struct {
	Name  string // DNS label, unique in the task, at most 40 characters
	Image string
	Run   string // shell script, run with sh -ec in /code
	Env   map[string]string
	// SecretEnv is kept in a Secret named after the Job, given only to the
	// container that runs Run, and deleted with the Job.
	SecretEnv map[string]string
	// UploadURL, when set: after Run succeeds, a second container (the
	// runtime's tool image, which has curl) packs every file under /code
	// that the code archive did not contain, as "code/...", and all of
	// $HOME, as "home/...", into a gzip tar and POSTs it here.
	UploadURL   string
	MemoryMiB   int
	TimeoutSecs int // the Job fails after this long
	// NoCode: no code or prepared download and no code volume; Run starts
	// in /tmp. Such a Job (the push Job, milestone 5) runs in the runtime's
	// fixed headroom beside the task's limits, at most NoCodeMemoryMiB, so
	// adding it never changes the services' share or restarts them.
	NoCode bool
}

// NoCodeMemoryMiB is the memory all NoCode Jobs of a task may use together.
const NoCodeMemoryMiB = 256

// JobStatus is one Job's outcome.
type JobStatus struct {
	Done   bool // finished successfully
	Failed bool // finished with an error or ran past TimeoutSecs
	// Message is, on failure, the last lines of its output; when Done, the
	// termination message its Run wrote (/dev/termination-log), which the
	// push script fills with its last line. Not redacted.
	Message string
	// ExitCode is the failed container's exit code; 0 when Done, running,
	// or ended without one (past TimeoutSecs).
	ExitCode int
}

// Limits of the whole namespace.
type Limits struct {
	MemoryMiB int // sum of all pods' limits
	CPUMilli  int
	Pods      int
	DiskMiB   int // ephemeral storage, code and caches included
}

// Status of a task's services.
type Status struct {
	Exists   bool // namespace exists and is not being deleted
	Deleting bool
	Ready    map[string]bool // by service name
	Problems []string        // e.g. "web: CrashLoopBackOff: exit 1"; the task fails at once
	// Waiting are states the cluster retries by itself, such as an image pull
	// a registry refused once ("web: ImagePullBackOff: node:22"); they matter
	// only when a service is still not ready after its ready_timeout.
	Waiting []string
	// Jobs are the task's Jobs by name; a Job that is still running has a
	// zero JobStatus, one that does not exist has no entry.
	Jobs map[string]JobStatus
}

// Found is a namespace with this runner's labels, used by the repair loop.
type Found struct {
	Namespace string
	TaskID    string
	Deleting  bool
}

// Runtime runs tasks.
type Runtime interface {
	// Ensure creates or updates the namespace, its limits, network rules
	// and services. Safe to repeat.
	Ensure(ctx context.Context, s Spec) error
	// Status reports what exists now.
	Status(ctx context.Context, namespace string) (Status, error)
	// Delete starts removing the namespace and reports whether it is gone.
	// "Already gone" is success. Safe to repeat.
	Delete(ctx context.Context, namespace string) (gone bool, err error)
	// List returns this instance's namespaces.
	List(ctx context.Context, instance string) ([]Found, error)
	// Address is where the proxy reaches a service, "host:port".
	Address(namespace, service string, port int) string
	// CheckIsolation proves at start that network rules are enforced; the
	// runner refuses tasks when it fails.
	CheckIsolation(ctx context.Context) error
	// Exec runs a command in the main container of the service's running
	// pod and returns its exit code. It returns when the command ends or
	// ctx ends; ending ctx closes the streams but may leave the command
	// running, so the caller ends it with another Exec.
	Exec(ctx context.Context, namespace, service string, e Exec) (exitCode int, err error)
}

// Exec is one command for Runtime.Exec. Kubernetes exec takes no
// environment or working directory: Command sets them itself.
type Exec struct {
	Command []string
	Stdin   io.Reader // nil: none
	Stdout  io.Writer // required
	Stderr  io.Writer // required
}

// ProbeTask is the task label of the isolation probe's namespace
// ("sl-<instance>-probe"); it is never a real task.
const ProbeTask = "probe"

// Namespace is the task's namespace name: "sl-<instance>-<task id without
// dashes>" (at most 44 characters).
func Namespace(instance, taskID string) string {
	id := make([]byte, 0, 32)
	for i := 0; i < len(taskID); i++ {
		if taskID[i] != '-' {
			id = append(id, taskID[i])
		}
	}
	return "sl-" + instance + "-" + string(id)
}
