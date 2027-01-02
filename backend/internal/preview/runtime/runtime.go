// Package runtime is where a task's containers run. The only implementation
// today is kubernetes (one namespace per task); a Docker one would pass the
// same contract test. Nothing outside this package knows which is used.
package runtime

import "context"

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
	CodeURL  string
	Services []Service
	Limits   Limits
}

// Service is one long-running process of the preview.
type Service struct {
	Name      string // DNS label, unique in the task
	Image     string
	Run       string // shell command, run with sh -c in Dir
	Dir       string // relative to /code; "" is the repo root
	Port      int
	ReadyPath string            // HTTP path for readiness; "" means TCP port open
	ReadySecs int               // how long a start may take before it fails
	Env       map[string]string // final values, no ${...} left
	MemoryMiB int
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
