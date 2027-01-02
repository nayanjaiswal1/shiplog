package kubernetes

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const testProject = "5f1e2d3c-4b5a-4968-8776-655443322110"

// poolSpec is a waiting workspace: the agent service only, no Jobs.
func poolSpec(ns string) runtime.Spec {
	return runtime.Spec{
		Instance: testInstance, Pool: testProject, Namespace: ns,
		CodeURL:     "http://shiplog-runner.shiplog-runner.svc:8081/pool/x",
		CodeVersion: "base1",
		Limits:      runtime.Limits{MemoryMiB: 2048, CPUMilli: 2000, Pods: 20, DiskMiB: 4096},
		Services:    []runtime.Service{agentService()},
	}
}

// takeSpec is the task taking ns: its agent with task env, a data service
// and a newer commit.
func takeSpec(ns string) runtime.Spec {
	s := poolSpec(ns)
	s.Pool, s.TaskID, s.CodeVersion = "", testTask, "head2"
	agent := agentService()
	agent.Env = map[string]string{"ANTHROPIC_BASE_URL": "http://r:8083", "SHIPLOG_PASS": "p"}
	s.Services = []runtime.Service{agent, {Name: "redis", Image: "redis:7", Run: "redis-server", Port: 6379, ReadySecs: 30, MemoryMiB: 128, NoCode: true}}
	return s
}

func TestIsPoolName(t *testing.T) {
	for i := range 20 {
		if ns := runtime.PoolNamespace(testInstance); !isPoolName(testInstance, ns) {
			t.Fatalf("%d: %q not a pool name", i, ns)
		}
	}
	for _, ns := range []string{
		runtime.Namespace(testInstance, testTask),
		"sl-" + testInstance + "-w" + strings.Repeat("a", 30),
		"sl-" + testInstance + "-w" + strings.Repeat("a", 32),
		"sl-" + testInstance + "-w" + strings.Repeat("a", 30) + "1",
		"sl-zz99zz99-w" + strings.Repeat("a", 31),
	} {
		if isPoolName(testInstance, ns) {
			t.Errorf("%q taken for a pool name", ns)
		}
	}
}

func TestValidatePool(t *testing.T) {
	r, _ := newTest(t)
	poolNS := runtime.PoolNamespace(testInstance)
	if _, err := r.validate(poolSpec(poolNS)); err != nil {
		t.Errorf("pool spec: %v", err)
	}
	if _, err := r.validate(takeSpec(poolNS)); err != nil {
		t.Errorf("task on a pool name: %v", err)
	}
	for name, change := range map[string]func(*runtime.Spec){
		"both":                   func(s *runtime.Spec) { s.TaskID = testTask },
		"neither":                func(s *runtime.Spec) { s.Pool = "" },
		"bad pool":               func(s *runtime.Spec) { s.Pool = "a b" },
		"task's own name":        func(s *runtime.Spec) { s.Namespace = runtime.Namespace(testInstance, testTask) },
		"other instance prefix":  func(s *runtime.Spec) { s.Namespace = runtime.PoolNamespace("zz99zz99") },
		"outside the prefix":     func(s *runtime.Spec) { s.Namespace = "default" },
		"jobs in a pool":         func(s *runtime.Spec) { s.Jobs = []runtime.Job{okJob("a")} },
		"other checks still run": func(s *runtime.Spec) { s.Services[0].MemoryMiB = 8 },
	} {
		s := poolSpec(poolNS)
		change(&s)
		if _, err := r.validate(s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	s := twoServices()
	s.Namespace = "sl-" + testInstance + "-other"
	if _, err := r.validate(s); err == nil {
		t.Error("task in a namespace that is neither its own nor a pool name: accepted")
	}
}

// labelled checks the waiting-workspace or task labels of one object.
func labelled(t *testing.T, kind string, got map[string]string, pool, task string) {
	t.Helper()
	if got[runtime.LabelManagedBy] != runtime.ManagedBy || got[runtime.LabelInstance] != testInstance ||
		got[runtime.LabelPool] != pool || got[runtime.LabelTask] != task {
		t.Errorf("%s labels = %v, want pool %q task %q", kind, got, pool, task)
	}
	if _, ok := got[runtime.LabelPool]; ok && pool == "" {
		t.Errorf("%s keeps %s", kind, runtime.LabelPool)
	}
	if _, ok := got[runtime.LabelTask]; ok && task == "" {
		t.Errorf("%s has %s", kind, runtime.LabelTask)
	}
}

// allLabelled checks the namespace and every object the runner made in it.
func allLabelled(t *testing.T, r *Runtime, ns, pool, task string) {
	t.Helper()
	ctx := context.Background()
	c := r.c
	n, err := c.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	labelled(t, "namespace", n.Labels, pool, task)
	if n.Labels[labelPodSecurity] != "restricted" {
		t.Errorf("namespace pod security = %v", n.Labels)
	}
	rb, _ := c.RbacV1().RoleBindings(ns).Get(ctx, taskRole, metav1.GetOptions{})
	labelled(t, "role binding", rb.Labels, pool, task)
	rq, _ := c.CoreV1().ResourceQuotas(ns).Get(ctx, quotaName, metav1.GetOptions{})
	labelled(t, "quota", rq.Labels, pool, task)
	lr, _ := c.CoreV1().LimitRanges(ns).Get(ctx, limitsName, metav1.GetOptions{})
	labelled(t, "limit range", lr.Labels, pool, task)
	np, _ := c.NetworkingV1().NetworkPolicies(ns).Get(ctx, policyName, metav1.GetOptions{})
	labelled(t, "network policy", np.Labels, pool, task)
	pvc, _ := c.CoreV1().PersistentVolumeClaims(ns).Get(ctx, claimName, metav1.GetOptions{})
	labelled(t, "claim", pvc.Labels, pool, task)
	deps, err := c.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deps.Items {
		labelled(t, "deployment "+d.Name, d.Labels, pool, task)
		labelled(t, "pod template "+d.Name, d.Spec.Template.Labels, pool, task)
		sel := d.Spec.Selector.MatchLabels
		if _, ok := sel[runtime.LabelTask]; ok {
			t.Errorf("deployment %s selector %v names the task: it could not survive the swap", d.Name, sel)
		}
		if _, ok := sel[runtime.LabelPool]; ok {
			t.Errorf("deployment %s selector %v names the pool", d.Name, sel)
		}
	}
	svcs, _ := c.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
	for _, s := range svcs.Items {
		labelled(t, "service "+s.Name, s.Labels, pool, task)
		labelled(t, "service selector "+s.Name, s.Spec.Selector, pool, task)
	}
}

func TestEnsurePoolAndTake(t *testing.T) {
	r, c := newTest(t)
	ctx := context.Background()
	ns := runtime.PoolNamespace(testInstance)
	pool := poolSpec(ns)
	for range 2 {
		if err := r.Ensure(ctx, pool); err != nil {
			t.Fatalf("Ensure pool: %v", err)
		}
	}
	allLabelled(t, r, ns, testProject, "")
	rq, _ := c.CoreV1().ResourceQuotas(ns).Get(ctx, quotaName, metav1.GetOptions{})
	if got := rq.Spec.Hard[corev1.ResourcePods]; got.Cmp(q("20")) != 0 {
		t.Errorf("pool quota pods = %s", got.String())
	}
	np, _ := c.NetworkingV1().NetworkPolicies(ns).Get(ctx, policyName, metav1.GetOptions{})
	checkNetworkPolicy(t, np)
	pvc, _ := c.CoreV1().PersistentVolumeClaims(ns).Get(ctx, claimName, metav1.GetOptions{})
	agent, _ := c.AppsV1().Deployments(ns).Get(ctx, "shiplog-agent", metav1.GetOptions{})
	checkDeployment(t, agent, pool.Services[0])
	found, err := r.List(ctx, testInstance)
	if err != nil || !slices.Equal(found, []runtime.Found{{Namespace: ns, Pool: testProject}}) {
		t.Errorf("List = %+v, %v", found, err)
	}

	take := takeSpec(ns)
	for range 2 {
		if err := r.Ensure(ctx, take); err != nil {
			t.Fatalf("Ensure take: %v", err)
		}
	}
	allLabelled(t, r, ns, "", testTask)
	// The volume and the Deployment are the same objects: the code is
	// refilled in place at the new version.
	pvc2, _ := c.CoreV1().PersistentVolumeClaims(ns).Get(ctx, claimName, metav1.GetOptions{})
	agent2, _ := c.AppsV1().Deployments(ns).Get(ctx, "shiplog-agent", metav1.GetOptions{})
	if pvc2.UID != pvc.UID || agent2.UID != agent.UID {
		t.Error("taking replaced the claim or the agent's Deployment")
	}
	if !maps.Equal(agent2.Spec.Selector.MatchLabels, agent.Spec.Selector.MatchLabels) {
		t.Errorf("selector changed: %v -> %v", agent.Spec.Selector.MatchLabels, agent2.Spec.Selector.MatchLabels)
	}
	if v := envOf(agent2.Spec.Template.Spec.InitContainers[1])["CODE_VERSION"]; v != "head2" {
		t.Errorf("CODE_VERSION = %q", v)
	}
	if _, err := c.AppsV1().Deployments(ns).Get(ctx, "redis", metav1.GetOptions{}); err != nil {
		t.Errorf("task service missing: %v", err)
	}
	found, err = r.List(ctx, testInstance)
	if err != nil || !slices.Equal(found, []runtime.Found{{Namespace: ns, TaskID: testTask}}) {
		t.Errorf("List after take = %+v, %v", found, err)
	}

	// Once taken, a pool Spec may not claim it back, nor another task take it.
	if err := r.Ensure(ctx, pool); err == nil {
		t.Error("pool Spec re-applied to a taken workspace")
	}
	other := takeSpec(ns)
	other.TaskID = "11111111-2222-4333-8444-555555555555"
	if err := r.Ensure(ctx, other); err == nil {
		t.Error("a second task took a taken workspace")
	}
	n, _ := c.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	labelled(t, "namespace after refusals", n.Labels, "", testTask)
}

func TestEnsureTakeRefused(t *testing.T) {
	ctx := context.Background()
	ns := runtime.PoolNamespace(testInstance)

	r, _ := newTest(t)
	if err := r.Ensure(ctx, takeSpec(ns)); err == nil {
		t.Error("a task made a pool-named namespace that did not exist")
	}

	other := poolSpec(ns)
	other.Pool = "another-project"
	r, _ = newTest(t)
	if err := r.Ensure(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := r.Ensure(ctx, poolSpec(ns)); err == nil {
		t.Error("a pool Spec took another project's workspace")
	}

	foreign := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{runtime.LabelPool: testProject}}}
	r, _ = newTest(t, foreign)
	if err := r.Ensure(ctx, takeSpec(ns)); err == nil {
		t.Error("took a namespace without the runner's labels")
	}
	plain := managedNS(ns, testInstance, "")
	delete(plain.Labels, runtime.LabelTask)
	r, _ = newTest(t, plain)
	if err := r.Ensure(ctx, takeSpec(ns)); err == nil {
		t.Error("took a managed namespace that is not a waiting workspace")
	}
}

func TestLabelPatch(t *testing.T) {
	want := map[string]string{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelTask: "t"}
	if p := labelPatch(maps.Clone(want), want); p != nil {
		t.Errorf("same labels: %s", p)
	}
	have := map[string]string{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelPool: "p", "other": "x"}
	got := string(labelPatch(have, want))
	if got != `{"metadata":{"labels":{"shiplog.dev/pool":null,"shiplog.dev/task":"t"}}}` {
		t.Errorf("patch = %s", got)
	}
}

func replicas(t *testing.T, r *Runtime, ns, name string) int32 {
	t.Helper()
	d, err := r.c.AppsV1().Deployments(ns).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return *d.Spec.Replicas
}

func TestEnsureAsleep(t *testing.T) {
	r, c := newTest(t)
	ctx := context.Background()
	s := twoServices()
	s.Services = append(s.Services, runtime.Service{Name: "redis", Image: "redis:7", Run: "redis-server", Port: 6379, ReadySecs: 30, MemoryMiB: 128, NoCode: true})
	s.Jobs = []runtime.Job{okJob("prepare")}
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Asleep = true
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int32{"web": 0, "api": 0, "redis": 1} {
		if got := replicas(t, r, s.Namespace, name); got != want {
			t.Errorf("asleep %s replicas = %d, want %d", name, got, want)
		}
	}
	for _, name := range []string{"web", "api", "redis"} {
		if _, err := c.CoreV1().Services(s.Namespace).Get(ctx, name, metav1.GetOptions{}); err != nil {
			t.Errorf("asleep: service %s gone: %v", name, err)
		}
	}
	if _, err := c.CoreV1().PersistentVolumeClaims(s.Namespace).Get(ctx, claimName, metav1.GetOptions{}); err != nil {
		t.Errorf("asleep: claim gone: %v", err)
	}
	if _, err := c.BatchV1().Jobs(s.Namespace).Get(ctx, "prepare", metav1.GetOptions{}); err != nil {
		t.Errorf("asleep: job gone: %v", err)
	}
	if _, err := c.NetworkingV1().NetworkPolicies(s.Namespace).Get(ctx, policyName, metav1.GetOptions{}); err != nil {
		t.Errorf("asleep: network policy gone: %v", err)
	}

	s.Asleep = false
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"web", "api", "redis"} {
		if got := replicas(t, r, s.Namespace, name); got != 1 {
			t.Errorf("awake %s replicas = %d", name, got)
		}
	}
}

func TestStatusAsleep(t *testing.T) {
	ns := runtime.Namespace(testInstance, testTask)
	zero := int32(0)
	web := deployment("web", 0, 2)
	web.Spec.Replicas = &zero
	web.Status = appsv1.DeploymentStatus{ObservedGeneration: 2}
	web.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentReplicaFailure, Status: corev1.ConditionTrue, Reason: "x"}}
	crash := corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
	healthy := corev1.ContainerStatus{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	r, _ := newTest(t, managedNS(ns, testInstance, testTask), web, deployment("redis", 1, 2),
		pod("web-1", "web", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{crash}}),
		pod("redis-1", "redis", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{healthy}}))
	st, err := r.Status(context.Background(), ns)
	if err != nil {
		t.Fatal(err)
	}
	if st.Ready["web"] || !st.Ready["redis"] || len(st.Problems) != 0 || len(st.Waiting) != 0 {
		t.Errorf("asleep status = %+v", st)
	}
	if _, ok := st.Ready["web"]; !ok {
		t.Error("asleep service missing from Ready")
	}
}
