// Package kubernetes runs tasks in Kubernetes: one namespace per task with
// its quota, limit defaults, network rules, Pod Security level and code
// volume, then a Deployment and (unless its port is 0) a ClusterIP Service
// for each service and a batch Job for each Job. Every object but Jobs,
// their Secrets and the code volume (created once, only its labels change)
// is made with server-side apply, so Ensure repeats safely. A waiting
// workspace (Spec.Pool) is the same namespace labelled with its project
// instead of a task, until a task takes it.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

// DefaultHelperImage runs the wait-for-rules and code containers and the
// isolation probe. It needs sh, nc, wget and tar.
const DefaultHelperImage = "busybox:1.37"

// DefaultRunnerLabels select the runner pods (contracts.md, network rules).
var DefaultRunnerLabels = map[string]string{"app.kubernetes.io/name": "shiplog-runner"}

// Settings of the runtime; see New for defaults.
type Settings struct {
	// Instance is the runner's instance id; the isolation probe runs in
	// "sl-<instance>-probe" and every Spec must carry the same instance.
	Instance string
	// RunnerNamespace is where the runner pods run (SHIPLOG_RUNNER_NAMESPACE).
	RunnerNamespace string
	// RunnerLabels select the runner pods; default DefaultRunnerLabels.
	RunnerLabels map[string]string
	// CodePort is the runner's code-server port that task pods may reach.
	CodePort int
	// Defaults fill zero fields of a Spec's Limits. Its own zero fields take
	// 4096 MiB memory, 4000 millicores, 20 pods and 10240 MiB disk.
	Defaults runtime.Limits
	// HelperImage; default DefaultHelperImage.
	HelperImage string
	// RESTConfig is the client's config, used by Exec; nil makes Exec fail.
	RESTConfig *rest.Config
	// GatewayPort is the runner's model-gateway port that task pods may
	// reach (milestone 2); 0 = no gateway rule.
	GatewayPort int
	// StorageClass of the task's code volume; "" = the cluster default.
	StorageClass string
	// ToolImage runs a Job's upload step; it has sh, tar, gzip and curl.
	// The runner passes its default toolchain image (milestone 1b).
	ToolImage string
	// DataNamespace holds the shared Postgres and MinIO; task pods may reach
	// its pods labelled app.kubernetes.io/part-of=shiplog-data on TCP 5432
	// and 9000 only. "" = no such rule (milestone 1b).
	DataNamespace string
}

// Runtime implements runtime.Runtime on a Kubernetes cluster.
type Runtime struct {
	c   k8s.Interface
	set Settings

	mu  sync.Mutex
	api *hostPort // Kubernetes API service, looked up once
}

var _ runtime.Runtime = (*Runtime)(nil)

var instanceRe = regexp.MustCompile(`^[a-z0-9]{8}$`)

// New checks the settings and fills in defaults.
func New(client k8s.Interface, s Settings) (*Runtime, error) {
	if client == nil {
		return nil, errors.New("kubernetes runtime: nil client")
	}
	if !instanceRe.MatchString(s.Instance) {
		return nil, fmt.Errorf("kubernetes runtime: instance %q must be 8 characters a-z, 0-9", s.Instance)
	}
	if errs := validation.IsDNS1123Label(s.RunnerNamespace); len(errs) > 0 {
		return nil, fmt.Errorf("kubernetes runtime: runner namespace %q: %s", s.RunnerNamespace, strings.Join(errs, "; "))
	}
	if s.CodePort < 1 || s.CodePort > 65535 {
		return nil, fmt.Errorf("kubernetes runtime: code port %d out of range", s.CodePort)
	}
	if s.GatewayPort < 0 || s.GatewayPort > 65535 || (s.GatewayPort != 0 && s.GatewayPort == s.CodePort) {
		return nil, fmt.Errorf("kubernetes runtime: gateway port %d out of range or equal to the code port", s.GatewayPort)
	}
	if len(s.RunnerLabels) == 0 {
		s.RunnerLabels = DefaultRunnerLabels
	}
	if s.HelperImage == "" {
		s.HelperImage = DefaultHelperImage
	}
	if strings.ContainsAny(s.HelperImage+s.ToolImage, " \t\r\n") {
		return nil, errors.New("kubernetes runtime: image names may not contain spaces")
	}
	if s.DataNamespace != "" {
		if errs := validation.IsDNS1123Label(s.DataNamespace); len(errs) > 0 {
			return nil, fmt.Errorf("kubernetes runtime: data namespace %q: %s", s.DataNamespace, strings.Join(errs, "; "))
		}
	}
	s.Defaults = fill(s.Defaults, runtime.Limits{MemoryMiB: 4096, CPUMilli: 4000, Pods: 20, DiskMiB: 10240})
	if s.Defaults.MemoryMiB < 0 || s.Defaults.CPUMilli < 0 || s.Defaults.Pods < 0 || s.Defaults.DiskMiB < 0 {
		return nil, errors.New("kubernetes runtime: negative default limits")
	}
	return &Runtime{c: client, set: s}, nil
}

func fill(l, d runtime.Limits) runtime.Limits {
	if l.MemoryMiB == 0 {
		l.MemoryMiB = d.MemoryMiB
	}
	if l.CPUMilli == 0 {
		l.CPUMilli = d.CPUMilli
	}
	if l.Pods == 0 {
		l.Pods = d.Pods
	}
	if l.DiskMiB == 0 {
		l.DiskMiB = d.DiskMiB
	}
	return l
}

func applyOpts() metav1.ApplyOptions {
	return metav1.ApplyOptions{FieldManager: fieldManager, Force: true}
}

// validate checks a Spec at the boundary and returns its final limits.
func (r *Runtime) validate(s runtime.Spec) (runtime.Limits, error) {
	if s.Instance != r.set.Instance {
		return runtime.Limits{}, fmt.Errorf("instance %q is not this runner's %q", s.Instance, r.set.Instance)
	}
	if (s.TaskID == "") == (s.Pool == "") {
		return runtime.Limits{}, errors.New("exactly one of task id and pool must be set")
	}
	if s.TaskID != "" && len(validation.IsValidLabelValue(s.TaskID)) > 0 {
		return runtime.Limits{}, fmt.Errorf("bad task id %q", s.TaskID)
	}
	if s.Pool != "" && len(validation.IsValidLabelValue(s.Pool)) > 0 {
		return runtime.Limits{}, fmt.Errorf("bad pool %q", s.Pool)
	}
	if !strings.HasPrefix(s.Namespace, "sl-"+s.Instance+"-") {
		return runtime.Limits{}, fmt.Errorf("namespace %q must start with sl-%s-", s.Namespace, s.Instance)
	}
	switch pool := isPoolName(s.Instance, s.Namespace); {
	case s.Pool != "" && !pool:
		return runtime.Limits{}, fmt.Errorf("namespace %q is not a waiting workspace's name", s.Namespace)
	case s.Pool != "" && len(s.Jobs) > 0:
		return runtime.Limits{}, errors.New("a waiting workspace runs no Jobs")
	case s.TaskID != "" && !pool && s.Namespace != runtime.Namespace(s.Instance, s.TaskID):
		return runtime.Limits{}, fmt.Errorf("namespace %q, want %q or a waiting workspace's", s.Namespace, runtime.Namespace(s.Instance, s.TaskID))
	}
	if errs := validation.IsDNS1123Label(s.Namespace); len(errs) > 0 {
		return runtime.Limits{}, fmt.Errorf("namespace %q: %s", s.Namespace, strings.Join(errs, "; "))
	}
	if !httpURL(s.CodeURL) {
		return runtime.Limits{}, errors.New("code url must be an http(s) URL")
	}
	if s.PreparedURL != "" && !httpURL(s.PreparedURL) {
		return runtime.Limits{}, errors.New("prepared url must be an http(s) URL")
	}
	if len(s.CodeVersion) > 100 || strings.ContainsAny(s.CodeVersion, " \t\r\n") {
		return runtime.Limits{}, errors.New("code version must be at most 100 characters without spaces")
	}
	lim := fill(s.Limits, r.set.Defaults)
	if n := len(s.Services) + len(s.Jobs); n > lim.Pods {
		return lim, fmt.Errorf("%d services and jobs, at most %d pods", n, lim.Pods)
	}
	if n := len(s.Services) + len(s.Jobs); n > 0 {
		code, data := shares(lim, s)
		if cpu, disk := min(code.CPUMilli, data.CPUMilli), min(code.DiskMiB, data.DiskMiB); cpu < 10 || disk < 64 {
			return lim, fmt.Errorf("limits too small for %d pods: %d millicores and %d MiB disk each", n, cpu, disk)
		}
	}
	seen := map[string]bool{}
	mem := 0
	for _, svc := range s.Services {
		if errs := validation.IsDNS1035Label(svc.Name); len(errs) > 0 {
			return lim, fmt.Errorf("service %q: %s", svc.Name, strings.Join(errs, "; "))
		}
		if seen[svc.Name] {
			return lim, fmt.Errorf("service %q twice", svc.Name)
		}
		seen[svc.Name] = true
		switch {
		case svc.Image == "" || strings.ContainsAny(svc.Image, " \t\r\n"):
			return lim, fmt.Errorf("service %s: bad image %q", svc.Name, svc.Image)
		case strings.TrimSpace(svc.Run) == "":
			return lim, fmt.Errorf("service %s: empty run", svc.Name)
		case svc.Port < 0 || svc.Port > 65535:
			return lim, fmt.Errorf("service %s: port %d out of range", svc.Name, svc.Port)
		case svc.Port == 0 && svc.ReadyPath != "":
			return lim, fmt.Errorf("service %s: a ready path needs a port", svc.Name)
		case svc.PersistentHome && svc.NoCode:
			return lim, fmt.Errorf("service %s: a persistent home needs the code volume, but the service has no code", svc.Name)
		case svc.NoCode && svc.Dir != "":
			return lim, fmt.Errorf("service %s: dir is set but the service has no code", svc.Name)
		case svc.Dir != "" && (path.IsAbs(svc.Dir) || path.Clean(svc.Dir) != svc.Dir || svc.Dir == ".." || strings.HasPrefix(svc.Dir, "../")):
			return lim, fmt.Errorf("service %s: dir %q must be a clean relative path inside the repo", svc.Name, svc.Dir)
		case svc.ReadyPath != "" && !strings.HasPrefix(svc.ReadyPath, "/"):
			return lim, fmt.Errorf("service %s: ready path %q must start with /", svc.Name, svc.ReadyPath)
		case svc.Port != 0 && svc.ReadySecs < 1:
			return lim, fmt.Errorf("service %s: ready timeout must be positive", svc.Name)
		case svc.MemoryMiB < 16:
			return lim, fmt.Errorf("service %s: memory %d MiB is below 16", svc.Name, svc.MemoryMiB)
		}
		if err := envNames(svc.Env); err != nil {
			return lim, fmt.Errorf("service %s: %w", svc.Name, err)
		}
		mem += svc.MemoryMiB
	}
	seen = map[string]bool{}
	noCode := 0
	for _, j := range s.Jobs {
		if err := r.validateJob(j, seen); err != nil {
			return lim, err
		}
		if j.NoCode {
			noCode += j.MemoryMiB
		} else {
			mem += j.MemoryMiB
		}
	}
	if noCode > runtime.NoCodeMemoryMiB {
		return lim, fmt.Errorf("jobs without code need %d MiB, at most %d MiB", noCode, runtime.NoCodeMemoryMiB)
	}
	if mem > lim.MemoryMiB {
		return lim, fmt.Errorf("services and jobs need %d MiB, the task limit is %d MiB", mem, lim.MemoryMiB)
	}
	return lim, nil
}

// maxJobName keeps Job names, and the pod names made from them, short.
const maxJobName = 40

func (r *Runtime) validateJob(j runtime.Job, seen map[string]bool) error {
	if errs := validation.IsDNS1123Label(j.Name); len(errs) > 0 || len(j.Name) > maxJobName {
		return fmt.Errorf("job %q: must be a DNS label of at most %d characters", j.Name, maxJobName)
	}
	if seen[j.Name] {
		return fmt.Errorf("job %q twice", j.Name)
	}
	seen[j.Name] = true
	switch {
	case j.Image == "" || strings.ContainsAny(j.Image, " \t\r\n"):
		return fmt.Errorf("job %s: bad image %q", j.Name, j.Image)
	case strings.TrimSpace(j.Run) == "":
		return fmt.Errorf("job %s: empty run", j.Name)
	case j.MemoryMiB < 16:
		return fmt.Errorf("job %s: memory %d MiB is below 16", j.Name, j.MemoryMiB)
	case j.TimeoutSecs < 1:
		return fmt.Errorf("job %s: timeout must be positive", j.Name)
	case j.UploadURL != "" && !httpURL(j.UploadURL):
		return fmt.Errorf("job %s: upload url must be an http(s) URL", j.Name)
	case j.UploadURL != "" && r.set.ToolImage == "":
		return fmt.Errorf("job %s: uploads need the runtime's tool image, which is not set", j.Name)
	case j.UploadURL != "" && j.NoCode:
		return fmt.Errorf("job %s: an upload needs the code", j.Name)
	}
	if err := envNames(j.Env); err != nil {
		return fmt.Errorf("job %s: %w", j.Name, err)
	}
	if err := envNames(j.SecretEnv); err != nil {
		return fmt.Errorf("job %s: secret %w", j.Name, err)
	}
	for k := range j.SecretEnv {
		if _, ok := j.Env[k]; ok || k == "HOME" {
			return fmt.Errorf("job %s: %s is both a secret and a plain variable", j.Name, k)
		}
	}
	return nil
}

func envNames(vars map[string]string) error {
	for k := range vars {
		if errs := validation.IsEnvVarName(k); len(errs) > 0 {
			return fmt.Errorf("env %q: %s", k, strings.Join(errs, "; "))
		}
	}
	return nil
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// serviceAddress finds a Service's ClusterIP and the port named portName
// (or its first port).
func (r *Runtime) serviceAddress(ctx context.Context, ns, name, portName string) (hostPort, error) {
	svc, err := r.c.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return hostPort{}, fmt.Errorf("get service %s/%s: %w", ns, name, err)
	}
	if svc.Spec.ClusterIP == "" || svc.Spec.ClusterIP == corev1.ClusterIPNone || len(svc.Spec.Ports) == 0 {
		return hostPort{}, fmt.Errorf("service %s/%s has no cluster address", ns, name)
	}
	port := svc.Spec.Ports[0].Port
	for _, p := range svc.Spec.Ports {
		if p.Name == portName {
			port = p.Port
		}
	}
	return hostPort{Host: svc.Spec.ClusterIP, Port: port}, nil
}

// apiAddress is the Kubernetes API service address the wait-for-rules
// loop must see refused. It is looked up once and cached on success.
func (r *Runtime) apiAddress(ctx context.Context) (hostPort, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.api != nil {
		return *r.api, nil
	}
	a, err := r.serviceAddress(ctx, "default", "kubernetes", "https")
	if err != nil {
		return hostPort{}, err
	}
	r.api = &a
	return a, nil
}

// isPoolName reports a waiting workspace's namespace name, as made by
// runtime.PoolNamespace: "sl-<instance>-w" and 31 characters of [a-z2-7].
// A task's own name never matches: a task id has no "w".
func isPoolName(instance, ns string) bool {
	rest, ok := strings.CutPrefix(ns, "sl-"+instance+"-w")
	if !ok || len(rest) != 31 {
		return false
	}
	return strings.Trim(rest, "abcdefghijklmnopqrstuvwxyz234567") == ""
}

// checkOwner checks, for a waiting workspace's name, who holds the
// namespace now. A pool Spec may create it or re-apply it while it carries
// LabelPool of the same project and no task; a task may take an existing
// one that carries LabelPool, or re-apply one it already took. A task's own
// namespace needs no check.
func (r *Runtime) checkOwner(ctx context.Context, s runtime.Spec) error {
	if !isPoolName(s.Instance, s.Namespace) {
		return nil
	}
	ns, err := r.c.CoreV1().Namespaces().Get(ctx, s.Namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if s.Pool != "" {
			return nil
		}
		return errors.New("a task takes only an existing waiting workspace, and this one does not exist")
	}
	if err != nil {
		return fmt.Errorf("get namespace: %w", err)
	}
	l := ns.Labels
	if l[runtime.LabelManagedBy] != runtime.ManagedBy || l[runtime.LabelInstance] != s.Instance {
		return errors.New("namespace is not this runner's")
	}
	switch task, pool := l[runtime.LabelTask], l[runtime.LabelPool]; {
	case s.Pool != "" && task != "":
		return fmt.Errorf("waiting workspace was taken by task %s", task)
	case s.Pool != "" && pool != s.Pool:
		return fmt.Errorf("waiting workspace belongs to project %q, not %q", pool, s.Pool)
	case s.TaskID != "" && task != "" && task != s.TaskID:
		return fmt.Errorf("waiting workspace was taken by task %s", task)
	case s.TaskID != "" && task == "" && pool == "":
		return errors.New("namespace is neither a waiting workspace nor this task's")
	}
	return nil
}

// baseLabels are the labels of the namespace and every object in it:
// LabelPool for a waiting workspace, LabelTask for a task, never both.
func baseLabels(s runtime.Spec) map[string]string {
	if s.Pool != "" {
		return map[string]string{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelInstance: s.Instance, runtime.LabelPool: s.Pool}
	}
	return labelsFor(s.Instance, s.TaskID)
}

// selectorLabels select a service's pods. A Deployment's selector cannot
// change, so in a waiting workspace's namespace it leaves out LabelPool and
// LabelTask and survives the swap; a task's own namespace keeps the
// selector it always had.
func selectorLabels(s runtime.Spec, service string) map[string]string {
	if !isPoolName(s.Instance, s.Namespace) {
		return serviceLabels(s.Instance, s.TaskID, service)
	}
	return map[string]string{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelInstance: s.Instance, runtime.LabelService: service}
}

// Ensure makes the namespace match s. With TaskID on a waiting workspace
// it takes it: the namespace's apply, the first write, swaps LabelPool for
// LabelTask, and every apply after it re-labels its object the same way
// (server-side apply drops the labels this field manager no longer sets).
func (r *Runtime) Ensure(ctx context.Context, s runtime.Spec) error {
	lim, err := r.validate(s)
	if err != nil {
		return fmt.Errorf("ensure: %w", err)
	}
	api, err := r.apiAddress(ctx)
	if err != nil {
		return fmt.Errorf("ensure %s: %w", s.Namespace, err)
	}
	if err := r.checkOwner(ctx, s); err != nil {
		return fmt.Errorf("ensure %s: %w", s.Namespace, err)
	}
	base := baseLabels(s)
	cv1 := r.c.CoreV1()

	ns, err := cv1.Namespaces().Apply(ctx, namespaceAC(s.Namespace, base), applyOpts())
	if err != nil {
		return fmt.Errorf("ensure %s: apply namespace: %w", s.Namespace, err)
	}
	if ns.DeletionTimestamp != nil {
		return fmt.Errorf("ensure %s: namespace is being deleted", s.Namespace)
	}
	if err := r.bind(ctx, s.Namespace, base); err != nil {
		return fmt.Errorf("ensure %s: %w", s.Namespace, err)
	}
	// Limits and network rules come before any pod. The first namespaced
	// write waits for the RoleBinding to reach the authorizer.
	if err := untilBound(ctx, func() error {
		_, err := cv1.ResourceQuotas(s.Namespace).Apply(ctx, quotaAC(s.Namespace, base, lim), applyOpts())
		return err
	}); err != nil {
		return fmt.Errorf("ensure %s: apply quota: %w", s.Namespace, err)
	}
	if _, err := cv1.LimitRanges(s.Namespace).Apply(ctx, limitRangeAC(s.Namespace, base), applyOpts()); err != nil {
		return fmt.Errorf("ensure %s: apply limit range: %w", s.Namespace, err)
	}
	if _, err := r.c.NetworkingV1().NetworkPolicies(s.Namespace).Apply(ctx, networkPolicyAC(s.Namespace, base, r.set), applyOpts()); err != nil {
		return fmt.Errorf("ensure %s: apply network policy: %w", s.Namespace, err)
	}
	if err := r.ensureClaim(ctx, s.Namespace, base, lim); err != nil {
		return fmt.Errorf("ensure %s: %w", s.Namespace, err)
	}

	codeShare, dataShare := shares(lim, s)
	parts := func(memMiB int, code, prepare bool) podParts {
		return podParts{spec: s, api: api, helper: r.set.HelperImage, sh: codeShare, memMiB: memMiB, code: code, prepare: prepare}
	}
	want, wantSvc := map[string]bool{}, map[string]bool{}
	for _, svc := range s.Services {
		want[svc.Name] = true
		l := maps.Clone(base)
		l[runtime.LabelService] = svc.Name
		if svc.Port != 0 {
			wantSvc[svc.Name] = true
			if _, err := cv1.Services(s.Namespace).Apply(ctx, serviceAC(s.Namespace, l, svc), applyOpts()); err != nil {
				return fmt.Errorf("ensure %s: apply service %s: %w", s.Namespace, svc.Name, err)
			}
		}
		p := parts(svc.MemoryMiB, !svc.NoCode, true)
		p.svc = &svc
		if svc.NoCode {
			p.sh = dataShare
		}
		dep := deploymentAC(s.Namespace, l, selectorLabels(s, svc.Name), svc, p)
		if _, err := r.c.AppsV1().Deployments(s.Namespace).Apply(ctx, dep, applyOpts()); err != nil {
			return fmt.Errorf("ensure %s: apply deployment %s: %w", s.Namespace, svc.Name, err)
		}
	}
	if err := r.prune(ctx, s, want, wantSvc); err != nil {
		return err
	}
	if err := r.ensureJobs(ctx, s, func(j runtime.Job) podParts {
		if j.NoCode {
			// Outside the task's share: adding it changes no service's pod.
			return podParts{spec: s, api: api, helper: r.set.HelperImage, sh: noCodeShare, memMiB: j.MemoryMiB}
		}
		return parts(j.MemoryMiB, true, j.UploadURL == "")
	}); err != nil {
		return fmt.Errorf("ensure %s: %w", s.Namespace, err)
	}
	return nil
}

// bind gives the runner its task rights in ns (see taskRole).
func (r *Runtime) bind(ctx context.Context, ns string, labels map[string]string) error {
	if _, err := r.c.RbacV1().RoleBindings(ns).Apply(ctx, roleBindingAC(ns, labels, r.set.RunnerNamespace), applyOpts()); err != nil {
		return fmt.Errorf("apply role binding: %w", err)
	}
	return nil
}

// bindWait bounds how long a new RoleBinding may take to authorize.
var bindWait = 10 * time.Second

// untilBound runs f until it is not refused as Forbidden, for up to
// bindWait: RBAC caches pick up a new RoleBinding a moment after it exists.
func untilBound(ctx context.Context, f func() error) error {
	deadline := time.Now().Add(bindWait)
	for {
		err := f()
		if !apierrors.IsForbidden(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// prune deletes the namespace's Deployments whose service is no longer in
// the spec (the config changed), and Services not in wantSvc (gone, or Port
// 0). It selects by instance only, so a waiting workspace's objects the
// taking task does not re-apply go too.
func (r *Runtime) prune(ctx context.Context, s runtime.Spec, want, wantSvc map[string]bool) error {
	opts := metav1.ListOptions{LabelSelector: labels.SelectorFromSet(labels.Set{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelInstance: s.Instance}).String()}
	// ponytail: unpaged lists; a task namespace holds at most a few of our
	// objects (quota and config cap them), page if that ever changes.
	deps, err := r.c.AppsV1().Deployments(s.Namespace).List(ctx, opts)
	if err != nil {
		return fmt.Errorf("ensure %s: list deployments: %w", s.Namespace, err)
	}
	for _, d := range deps.Items {
		if name := d.Labels[runtime.LabelService]; !want[name] {
			if err := r.c.AppsV1().Deployments(s.Namespace).Delete(ctx, d.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("ensure %s: delete old deployment %s: %w", s.Namespace, d.Name, err)
			}
		}
	}
	svcs, err := r.c.CoreV1().Services(s.Namespace).List(ctx, opts)
	if err != nil {
		return fmt.Errorf("ensure %s: list services: %w", s.Namespace, err)
	}
	for _, sv := range svcs.Items {
		if name := sv.Labels[runtime.LabelService]; !wantSvc[name] {
			if err := r.c.CoreV1().Services(s.Namespace).Delete(ctx, sv.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("ensure %s: delete old service %s: %w", s.Namespace, sv.Name, err)
			}
		}
	}
	return nil
}

// Status reports the namespace's services and their problems.
func (r *Runtime) Status(ctx context.Context, namespace string) (runtime.Status, error) {
	st := runtime.Status{Ready: map[string]bool{}, Problems: []string{}, Waiting: []string{}, Jobs: map[string]runtime.JobStatus{}}
	ns, err := r.c.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("status %s: get namespace: %w", namespace, err)
	}
	if ns.DeletionTimestamp != nil || ns.Status.Phase == corev1.NamespaceTerminating {
		st.Deleting = true
		return st, nil
	}
	st.Exists = true

	opts := metav1.ListOptions{LabelSelector: runtime.LabelManagedBy + "=" + runtime.ManagedBy}
	// ponytail: unpaged lists, bounded by the namespace's quota (pods) and
	// the config's service limit.
	deps, err := r.c.AppsV1().Deployments(namespace).List(ctx, opts)
	if err != nil {
		return st, fmt.Errorf("status %s: list deployments: %w", namespace, err)
	}
	pods, err := r.c.CoreV1().Pods(namespace).List(ctx, opts)
	if err != nil {
		return st, fmt.Errorf("status %s: list pods: %w", namespace, err)
	}
	asleep := map[string]bool{}
	for _, d := range deps.Items {
		name := d.Labels[runtime.LabelService]
		if d.Spec.Replicas != nil && *d.Spec.Replicas == 0 {
			// Scaled to zero by Spec.Asleep: not ready, and its pods going
			// away are no problem.
			st.Ready[name], asleep[name] = false, true
			continue
		}
		if portless(&d) {
			st.Ready[name] = appRunning(pods.Items, name)
		} else {
			st.Ready[name] = deploymentReady(&d)
		}
		for _, c := range d.Status.Conditions {
			if c.Type == appsv1.DeploymentReplicaFailure && c.Status == corev1.ConditionTrue {
				st.Problems = append(st.Problems, fmt.Sprintf("%s: %s: %s", name, c.Reason, short(c.Message)))
			}
		}
	}
	if st.Jobs, err = r.jobStatuses(ctx, namespace, opts, pods.Items); err != nil {
		return st, fmt.Errorf("status %s: %w", namespace, err)
	}
	for _, p := range pods.Items {
		if p.Labels[labelJob] == "" && asleep[p.Labels[runtime.LabelService]] {
			continue
		}
		st.Unpacking = st.Unpacking || p.Labels[labelJob] == "" && p.DeletionTimestamp == nil && unpacking(&p)
		for _, m := range podProblems(&p) {
			if m.retried {
				st.Waiting = append(st.Waiting, m.text)
			} else {
				st.Problems = append(st.Problems, m.text)
			}
		}
	}
	slices.Sort(st.Problems)
	st.Problems = slices.Compact(st.Problems)
	slices.Sort(st.Waiting)
	st.Waiting = slices.Compact(st.Waiting)
	return st, nil
}

// unpacking reports a pod whose code init container runs.
func unpacking(p *corev1.Pod) bool {
	return slices.ContainsFunc(p.Status.InitContainerStatuses, func(c corev1.ContainerStatus) bool {
		return c.Name == "code" && c.State.Running != nil
	})
}

// portless reports a Port 0 service's Deployment: its app container has no
// ports (deploymentAC).
func portless(d *appsv1.Deployment) bool {
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name == "app" {
			return len(c.Ports) == 0
		}
	}
	return false
}

// appRunning reports whether a pod of the service, not being deleted, has
// its app container running and ready.
func appRunning(pods []corev1.Pod, service string) bool {
	for _, p := range pods {
		if p.Labels[runtime.LabelService] != service || p.Labels[labelJob] != "" || p.DeletionTimestamp != nil {
			continue
		}
		for _, c := range p.Status.ContainerStatuses {
			if c.Name == "app" && c.State.Running != nil && c.Ready {
				return true
			}
		}
	}
	return false
}

func deploymentReady(d *appsv1.Deployment) bool {
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	s := d.Status
	return s.ObservedGeneration >= d.Generation && s.UpdatedReplicas == want &&
		s.AvailableReplicas == want && s.Replicas == want && s.UnavailableReplicas == 0
}

// pullReasons are waiting reasons that keep the image from starting. Those
// marked true the kubelet retries by itself (a registry 429 or a DNS blip
// passes); the others cannot pass without a new spec.
var pullReasons = map[string]bool{
	"ImagePullBackOff": true, "ErrImagePull": true, "InvalidImageName": false,
	"ErrImageNeverPull": false, "CreateContainerConfigError": false, "CreateContainerError": false,
}

// problem is one short message about a pod, such as "web: CrashLoopBackOff:
// exit 1"; retried marks one the cluster may still get past.
type problem struct {
	text    string
	retried bool
}

func pullProblem(prefix string, w *corev1.ContainerStateWaiting, image string) (problem, bool) {
	if w == nil {
		return problem{}, false
	}
	retried, ok := pullReasons[w.Reason]
	return problem{text: fmt.Sprintf("%s%s: %s", prefix, w.Reason, image), retried: retried}, ok
}

// podProblems turns container states into short messages, such as
// "web: CrashLoopBackOff: exit 1" or "web: init wait-for-rules: exit 1: ...".
// A Job's pod ("job <name>: ...") reports only what keeps it from starting:
// how it ended is its JobStatus.
func podProblems(p *corev1.Pod) []problem {
	svc := p.Labels[runtime.LabelService]
	job := p.Labels[labelJob]
	if job != "" {
		svc = "job " + job
	}
	var out []problem
	add := func(s string) { out = append(out, problem{text: s}) }
	for _, c := range p.Status.InitContainerStatuses {
		prefix := svc + ": init " + c.Name
		if pp, ok := pullProblem(prefix+": ", c.State.Waiting, c.Image); ok {
			out = append(out, pp)
			continue
		}
		if job != "" {
			continue
		}
		t := c.State.Terminated
		if t == nil && c.State.Waiting != nil && c.State.Waiting.Reason == "CrashLoopBackOff" {
			t = c.LastTerminationState.Terminated
		}
		if t != nil && t.ExitCode != 0 {
			add(fmt.Sprintf("%s: %s", prefix, terminated(t)))
		}
	}
	for _, c := range p.Status.ContainerStatuses {
		prefix := svc + ": "
		if pp, ok := pullProblem(prefix, c.State.Waiting, c.Image); ok {
			out = append(out, pp)
			continue
		}
		if job != "" {
			continue
		}
		switch w := c.State.Waiting; {
		case w != nil && w.Reason == "CrashLoopBackOff":
			msg := prefix + "CrashLoopBackOff"
			if t := c.LastTerminationState.Terminated; t != nil {
				msg += ": " + terminated(t)
			}
			add(msg)
		case c.State.Terminated != nil && c.State.Terminated.Reason == "OOMKilled":
			add(prefix + terminated(c.State.Terminated))
		case c.LastTerminationState.Terminated != nil && c.LastTerminationState.Terminated.Reason == "OOMKilled":
			add(prefix + terminated(c.LastTerminationState.Terminated))
		}
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable {
			add(fmt.Sprintf("%s: Unschedulable: %s", svc, short(c.Message)))
		}
	}
	return out
}

func terminated(t *corev1.ContainerStateTerminated) string {
	if t.Reason == "OOMKilled" {
		return "OOMKilled: out of memory"
	}
	s := "exit " + strconv.Itoa(int(t.ExitCode))
	if line := lastLine(t.Message); line != "" {
		s += ": " + short(line)
	}
	return s
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

func short(s string) string {
	const max = 160
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") + "..."
}

// Delete starts a foreground delete of the namespace and reports gone only
// once Get answers NotFound. It refuses namespaces without the runner's
// label.
func (r *Runtime) Delete(ctx context.Context, namespace string) (bool, error) {
	nss := r.c.CoreV1().Namespaces()
	ns, err := nss.Get(ctx, namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("delete %s: get: %w", namespace, err)
	}
	if ns.Labels[runtime.LabelManagedBy] != runtime.ManagedBy {
		return false, fmt.Errorf("delete %s: not managed by %s, refusing", namespace, runtime.ManagedBy)
	}
	if ns.DeletionTimestamp == nil {
		fg := metav1.DeletePropagationForeground
		err := nss.Delete(ctx, namespace, metav1.DeleteOptions{
			PropagationPolicy: &fg,
			Preconditions:     &metav1.Preconditions{UID: &ns.UID},
		})
		if apierrors.IsConflict(err) {
			return false, nil // replaced since the Get; the caller asks again
		}
		if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete %s: %w", namespace, err)
		}
	}
	_, err = nss.Get(ctx, namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("delete %s: check: %w", namespace, err)
	}
	return false, nil
}

// List returns the instance's namespaces.
func (r *Runtime) List(ctx context.Context, instance string) ([]runtime.Found, error) {
	if !instanceRe.MatchString(instance) {
		return nil, fmt.Errorf("list: bad instance %q", instance)
	}
	sel := labels.SelectorFromSet(labels.Set{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelInstance: instance}).String()
	out := []runtime.Found{}
	cont := ""
	for {
		page, err := r.c.CoreV1().Namespaces().List(ctx, metav1.ListOptions{LabelSelector: sel, Limit: 200, Continue: cont})
		if err != nil {
			return nil, fmt.Errorf("list namespaces: %w", err)
		}
		for _, ns := range page.Items {
			f := runtime.Found{
				Namespace: ns.Name,
				TaskID:    ns.Labels[runtime.LabelTask],
				Pool:      ns.Labels[runtime.LabelPool],
				Deleting:  ns.DeletionTimestamp != nil || ns.Status.Phase == corev1.NamespaceTerminating,
			}
			if f.Pool != "" {
				f.TaskID = ""
			}
			out = append(out, f)
		}
		if cont = page.Continue; cont == "" {
			return out, nil
		}
	}
}

// Address is the in-cluster address of a task's service.
func (r *Runtime) Address(namespace, service string, port int) string {
	return net.JoinHostPort(service+"."+namespace+".svc", strconv.Itoa(port))
}
