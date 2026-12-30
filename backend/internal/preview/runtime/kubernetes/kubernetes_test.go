package kubernetes

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const (
	testInstance = "ab12cd34"
	testTask     = "0d7e5c1a-4b2f-4c3d-9e8f-123456789abc"
)

func clusterServices() []k8sruntime.Object {
	return []k8sruntime.Object{
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "kubernetes", Namespace: "default"},
			Spec:       corev1.ServiceSpec{ClusterIP: "10.43.0.1", Ports: []corev1.ServicePort{{Name: "https", Port: 443}}},
		},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "kube-dns", Namespace: "kube-system"},
			Spec: corev1.ServiceSpec{ClusterIP: "10.43.0.10", Ports: []corev1.ServicePort{
				{Name: "dns", Port: 53, Protocol: corev1.ProtocolUDP}, {Name: "dns-tcp", Port: 53},
			}},
		},
	}
}

func newTest(t *testing.T, objs ...k8sruntime.Object) (*Runtime, *fake.Clientset) {
	t.Helper()
	return newTestWith(t, Settings{Instance: testInstance, RunnerNamespace: "shiplog-runner", CodePort: 8081}, objs...)
}

func newTestWith(t *testing.T, set Settings, objs ...k8sruntime.Object) (*Runtime, *fake.Clientset) {
	t.Helper()
	c := fake.NewClientset(append(clusterServices(), objs...)...)
	r, err := New(c, set)
	if err != nil {
		t.Fatal(err)
	}
	return r, c
}

func twoServices() runtime.Spec {
	ns := runtime.Namespace(testInstance, testTask)
	return runtime.Spec{
		Instance:  testInstance,
		TaskID:    testTask,
		Namespace: ns,
		CodeURL:   "http://shiplog-runner.shiplog-runner.svc:8081/code/" + testTask + "/secret",
		Limits:    runtime.Limits{MemoryMiB: 2048, CPUMilli: 2000, Pods: 20, DiskMiB: 4096},
		Services: []runtime.Service{
			{Name: "web", Image: "node:22-alpine", Run: "npm run dev", Dir: "frontend", Port: 3000, ReadyPath: "/", ReadySecs: 300,
				Env: map[string]string{"PUBLIC_URL": "https://x", "API_URL": "http://api:8090"}, MemoryMiB: 1024},
			{Name: "api", Image: "golang:1.26", Run: "go run .", Port: 8090, ReadySecs: 120, MemoryMiB: 512},
		},
	}
}

func q(s string) resource.Quantity { return resource.MustParse(s) }

func TestEnsureObjects(t *testing.T) {
	r, c := newTest(t)
	ctx := context.Background()
	s := twoServices()
	for range 2 { // Ensure repeats safely.
		if err := r.Ensure(ctx, s); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
	}
	base := map[string]string{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelInstance: testInstance, runtime.LabelTask: testTask}
	hasLabels := func(kind string, got map[string]string) {
		t.Helper()
		for k, v := range base {
			if got[k] != v {
				t.Errorf("%s label %s = %q, want %q", kind, k, got[k], v)
			}
		}
	}

	ns, err := c.CoreV1().Namespaces().Get(ctx, s.Namespace, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hasLabels("namespace", ns.Labels)
	if ns.Labels["pod-security.kubernetes.io/enforce"] != "restricted" || ns.Labels["pod-security.kubernetes.io/enforce-version"] != "latest" {
		t.Errorf("namespace pod security labels = %v", ns.Labels)
	}

	rb, err := c.RbacV1().RoleBindings(s.Namespace).Get(ctx, "shiplog-runner-task", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hasLabels("role binding", rb.Labels)
	if rb.RoleRef.Kind != "ClusterRole" || rb.RoleRef.Name != "shiplog-runner-task" || len(rb.Subjects) != 1 ||
		rb.Subjects[0].Kind != "ServiceAccount" || rb.Subjects[0].Name != "shiplog-runner" || rb.Subjects[0].Namespace != "shiplog-runner" {
		t.Errorf("role binding = %+v", rb)
	}

	rq, err := c.CoreV1().ResourceQuotas(s.Namespace).Get(ctx, "limits", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hasLabels("quota", rq.Labels)
	for name, want := range map[corev1.ResourceName]string{
		// The task's limits plus one NoCode Job's headroom (256 MiB, 500m, 4 GiB).
		"limits.memory": "2304Mi", "requests.memory": "2304Mi", "limits.cpu": "2500m", "requests.cpu": "2500m",
		"limits.ephemeral-storage": "6Gi", "requests.ephemeral-storage": "6Gi", "requests.storage": "2Gi",
		"pods": "20", "services.loadbalancers": "0", "services.nodeports": "0", "persistentvolumeclaims": "1",
	} {
		if got := rq.Spec.Hard[name]; got.Cmp(q(want)) != 0 {
			t.Errorf("quota %s = %s, want %s", name, got.String(), want)
		}
	}

	lr, err := c.CoreV1().LimitRanges(s.Namespace).Get(ctx, "defaults", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hasLabels("limit range", lr.Labels)
	if len(lr.Spec.Limits) != 1 || lr.Spec.Limits[0].Type != corev1.LimitTypeContainer || lr.Spec.Limits[0].Default.Memory().IsZero() {
		t.Errorf("limit range = %+v", lr.Spec.Limits)
	}

	np, err := c.NetworkingV1().NetworkPolicies(s.Namespace).Get(ctx, "default", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkNetworkPolicy(t, np)
	hasLabels("network policy", np.Labels)

	for _, svc := range s.Services {
		sv, err := c.CoreV1().Services(s.Namespace).Get(ctx, svc.Name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		hasLabels("service", sv.Labels)
		if sv.Spec.Type != corev1.ServiceTypeClusterIP || sv.Spec.Ports[0].Port != int32(svc.Port) || sv.Spec.Selector[runtime.LabelService] != svc.Name {
			t.Errorf("service %s = %+v", svc.Name, sv.Spec)
		}
		d, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, svc.Name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		hasLabels("deployment", d.Labels)
		hasLabels("pod template", d.Spec.Template.Labels)
		checkDeployment(t, d, svc)
	}
	if got := r.Address(s.Namespace, "web", 3000); got != "web."+s.Namespace+".svc:3000" {
		t.Errorf("Address = %q", got)
	}

	// A service dropped from the config is removed.
	s.Services = s.Services[:1]
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, "api", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("old deployment kept: %v", err)
	}
	if _, err := c.CoreV1().Services(s.Namespace).Get(ctx, "api", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("old service kept: %v", err)
	}
}

func checkNetworkPolicy(t *testing.T, np *networkingv1.NetworkPolicy) {
	t.Helper()
	spec := np.Spec
	if len(spec.PodSelector.MatchLabels) != 0 || !slices.Equal(spec.PolicyTypes, []networkingv1.PolicyType{"Ingress", "Egress"}) {
		t.Errorf("policy selects %v, types %v", spec.PodSelector, spec.PolicyTypes)
	}
	runnerPeer := func(p networkingv1.NetworkPolicyPeer) bool {
		return p.NamespaceSelector != nil && p.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] == "shiplog-runner" &&
			p.PodSelector != nil && p.PodSelector.MatchLabels["app.kubernetes.io/name"] == "shiplog-runner"
	}
	sameNS := func(p networkingv1.NetworkPolicyPeer) bool {
		return p.NamespaceSelector == nil && p.IPBlock == nil && p.PodSelector != nil && len(p.PodSelector.MatchLabels) == 0
	}
	if len(spec.Ingress) != 2 || !sameNS(spec.Ingress[0].From[0]) || !runnerPeer(spec.Ingress[1].From[0]) {
		t.Errorf("ingress = %+v", spec.Ingress)
	}
	if len(spec.Egress) != 4 {
		t.Fatalf("egress has %d rules", len(spec.Egress))
	}
	dns := spec.Egress[0]
	if dns.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" ||
		dns.To[0].PodSelector.MatchLabels["k8s-app"] != "kube-dns" || len(dns.Ports) != 2 ||
		*dns.Ports[0].Protocol != corev1.ProtocolUDP || dns.Ports[0].Port.IntVal != 53 ||
		*dns.Ports[1].Protocol != corev1.ProtocolTCP || dns.Ports[1].Port.IntVal != 53 {
		t.Errorf("dns egress = %+v", dns)
	}
	code := spec.Egress[1]
	if !runnerPeer(code.To[0]) || len(code.Ports) != 1 || code.Ports[0].Port.IntVal != 8081 {
		t.Errorf("runner egress = %+v", code)
	}
	if !sameNS(spec.Egress[2].To[0]) || len(spec.Egress[2].Ports) != 0 {
		t.Errorf("same-namespace egress = %+v", spec.Egress[2])
	}
	ip := spec.Egress[3].To[0].IPBlock
	if ip == nil || ip.CIDR != "0.0.0.0/0" || !slices.Equal(ip.Except, blockedRanges) || len(blockedRanges) != 7 ||
		!slices.Contains(ip.Except, "100.64.0.0/10") || !slices.Contains(ip.Except, "169.254.0.0/16") {
		t.Errorf("internet egress = %+v", ip)
	}
}

func checkDeployment(t *testing.T, d *appsv1.Deployment, svc runtime.Service) {
	t.Helper()
	if *d.Spec.Replicas != 1 || d.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Errorf("%s: replicas %d, strategy %s", svc.Name, *d.Spec.Replicas, d.Spec.Strategy.Type)
	}
	p := d.Spec.Template.Spec
	sc := p.SecurityContext
	if p.AutomountServiceAccountToken == nil || *p.AutomountServiceAccountToken ||
		p.EnableServiceLinks == nil || *p.EnableServiceLinks ||
		sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot ||
		*sc.RunAsUser != 1000 || *sc.RunAsGroup != 1000 || *sc.FSGroup != 1000 ||
		sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("%s: pod hardening = %+v", svc.Name, p)
	}
	if p.HostNetwork || p.HostPID || p.HostIPC {
		t.Errorf("%s: host namespaces in use", svc.Name)
	}
	vols := map[string]bool{}
	for _, v := range p.Volumes {
		switch {
		case v.Name == "code":
			if v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != "code" {
				t.Errorf("%s: code volume is not the task's claim: %+v", svc.Name, v)
			}
		case v.EmptyDir == nil || v.EmptyDir.SizeLimit == nil || v.EmptyDir.SizeLimit.IsZero():
			t.Errorf("%s: volume %s is not a sized emptyDir", svc.Name, v.Name)
		}
		vols[v.Name] = true
	}
	// A persistent home lives on the code volume, not in a home emptyDir.
	if len(vols) != 3-b2i(svc.PersistentHome) || !vols["code"] || vols["home"] == svc.PersistentHome || !vols["tmp"] {
		t.Errorf("%s: volumes = %v", svc.Name, vols)
	}
	if len(p.InitContainers) != 2 || p.InitContainers[0].Name != "wait-for-rules" || p.InitContainers[1].Name != "code" {
		t.Fatalf("%s: init containers = %+v", svc.Name, p.InitContainers)
	}
	all := append(slices.Clone(p.InitContainers), p.Containers...)
	for _, c := range all {
		cs := c.SecurityContext
		if cs == nil || cs.AllowPrivilegeEscalation == nil || *cs.AllowPrivilegeEscalation ||
			cs.Capabilities == nil || !slices.Equal(cs.Capabilities.Drop, []corev1.Capability{"ALL"}) || len(cs.Capabilities.Add) != 0 ||
			(cs.Privileged != nil && *cs.Privileged) {
			t.Errorf("%s/%s: container hardening = %+v", svc.Name, c.Name, cs)
		}
		for _, res := range []corev1.ResourceName{corev1.ResourceMemory, corev1.ResourceCPU, corev1.ResourceEphemeralStorage} {
			if _, ok := c.Resources.Limits[res]; !ok {
				t.Errorf("%s/%s: no %s limit", svc.Name, c.Name, res)
			}
			if _, ok := c.Resources.Requests[res]; !ok {
				t.Errorf("%s/%s: no %s request", svc.Name, c.Name, res)
			}
		}
	}
	wait := p.InitContainers[0]
	if wait.Image != DefaultHelperImage || envOf(wait)["API_HOST"] != "10.43.0.1" || envOf(wait)["API_PORT"] != "443" {
		t.Errorf("%s: wait-for-rules = %+v", svc.Name, wait)
	}
	code := p.InitContainers[1]
	ce := envOf(code)
	if code.Command[2] != volumeScript || !strings.HasPrefix(ce["CODE_URL"], "http://") || ce["SERVICE"] != svc.Name ||
		(ce["PERSISTENT_HOME"] == "1") != svc.PersistentHome {
		t.Errorf("%s: code container = %+v", svc.Name, code)
	}
	if h := code.Env[len(code.Env)-1]; h.Name != "HOSTNAME" || h.ValueFrom == nil || h.ValueFrom.FieldRef.FieldPath != "metadata.name" {
		t.Errorf("%s: code container HOSTNAME = %+v", svc.Name, h)
	}
	initMounts := mountsOf(code)
	wantInit := map[string]string{"/vol": "code|"}
	if !svc.PersistentHome {
		wantInit["/pack/home"] = "home|"
	}
	if !maps.Equal(initMounts, wantInit) {
		t.Errorf("%s: code container mounts = %v, want %v", svc.Name, initMounts, wantInit)
	}

	if len(p.Containers) != 1 {
		t.Fatalf("%s: %d containers", svc.Name, len(p.Containers))
	}
	app := p.Containers[0]
	if app.Image != svc.Image || !slices.Equal(app.Command, []string{"sh", "-c", svc.Run}) {
		t.Errorf("%s: app command = %v", svc.Name, app.Command)
	}
	if want := strings.TrimSuffix("/code/"+svc.Dir, "/"); app.WorkingDir != want {
		t.Errorf("%s: working dir %q, want %q", svc.Name, app.WorkingDir, want)
	}
	wantApp := map[string]string{"/code": "code|code", "/home/sl": "home|", "/tmp": "tmp|"}
	if svc.PersistentHome {
		wantApp["/home/sl"] = "code|home/" + svc.Name
	}
	if got := mountsOf(app); !maps.Equal(got, wantApp) {
		t.Errorf("%s: app mounts = %v, want %v", svc.Name, got, wantApp)
	}
	e := envOf(app)
	if e["HOME"] != "/home/sl" {
		t.Errorf("%s: HOME = %q", svc.Name, e["HOME"])
	}
	for k, v := range svc.Env {
		if e[k] != v {
			t.Errorf("%s: env %s = %q, want %q", svc.Name, k, e[k], v)
		}
	}
	if got := app.Resources.Limits.Memory(); got.Cmp(mib(svc.MemoryMiB)) != 0 {
		t.Errorf("%s: memory limit %s", svc.Name, got)
	}
	rp, sp := app.ReadinessProbe, app.StartupProbe
	if svc.Port == 0 {
		if rp != nil || sp != nil || app.LivenessProbe != nil || len(app.Ports) != 0 {
			t.Errorf("%s: port 0 service has probes or ports: %+v", svc.Name, app)
		}
		return
	}
	if rp == nil || sp == nil {
		t.Fatalf("%s: probes missing", svc.Name)
	}
	if svc.ReadyPath != "" {
		if rp.HTTPGet == nil || rp.HTTPGet.Path != svc.ReadyPath || rp.HTTPGet.Port.IntVal != int32(svc.Port) || sp.HTTPGet == nil {
			t.Errorf("%s: readiness = %+v", svc.Name, rp)
		}
	} else if rp.TCPSocket == nil || rp.TCPSocket.Port.IntVal != int32(svc.Port) || sp.TCPSocket == nil {
		t.Errorf("%s: readiness = %+v", svc.Name, rp)
	}
	if int(sp.PeriodSeconds*sp.FailureThreshold) < svc.ReadySecs {
		t.Errorf("%s: startup probe allows %ds, want %ds", svc.Name, sp.PeriodSeconds*sp.FailureThreshold, svc.ReadySecs)
	}
}

// mountsOf maps a container's mount paths to "volume|subPath".
func mountsOf(c corev1.Container) map[string]string {
	m := map[string]string{}
	for _, v := range c.VolumeMounts {
		m[v.MountPath] = v.Name + "|" + v.SubPath
	}
	return m
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func envOf(c corev1.Container) map[string]string {
	m := map[string]string{}
	for _, e := range c.Env {
		m[e.Name] = e.Value
	}
	return m
}

// A new RoleBinding authorizes a moment after it exists; Ensure waits for it.
func TestEnsureWaitsForRoleBinding(t *testing.T) {
	r, c := newTest(t)
	refused := 0
	c.PrependReactor("patch", "resourcequotas", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		if refused < 2 {
			refused++
			return true, nil, apierrors.NewForbidden(corev1.Resource("resourcequotas"), "limits", nil)
		}
		return false, nil, nil
	})
	if err := r.Ensure(context.Background(), twoServices()); err != nil || refused != 2 {
		t.Fatalf("Ensure = %v after %d refusals", err, refused)
	}
}

func TestEnsureRejects(t *testing.T) {
	r, _ := newTest(t)
	for name, change := range map[string]func(*runtime.Spec){
		"other instance":  func(s *runtime.Spec) { s.Instance = "zz99zz99" },
		"wrong namespace": func(s *runtime.Spec) { s.Namespace = "default" },
		"prepared url":    func(s *runtime.Spec) { s.PreparedURL = "ftp://x/y" },
		"nocode with dir": func(s *runtime.Spec) { s.Services[1].NoCode = true; s.Services[1].Dir = "x" },
		"job name long":   func(s *runtime.Spec) { s.Jobs = []runtime.Job{okJob(strings.Repeat("a", 41))} },
		"job twice":       func(s *runtime.Spec) { s.Jobs = []runtime.Job{okJob("a"), okJob("a")} },
		"job no run":      func(s *runtime.Spec) { j := okJob("a"); j.Run = " "; s.Jobs = []runtime.Job{j} },
		"job timeout":     func(s *runtime.Spec) { j := okJob("a"); j.TimeoutSecs = 0; s.Jobs = []runtime.Job{j} },
		"job memory over": func(s *runtime.Spec) { j := okJob("a"); j.MemoryMiB = 600; s.Jobs = []runtime.Job{j} },
		"job secret env": func(s *runtime.Spec) {
			j := okJob("a")
			j.SecretEnv = map[string]string{"A=B": "x"}
			s.Jobs = []runtime.Job{j}
		},
		"job secret twice": func(s *runtime.Spec) {
			j := okJob("a")
			j.Env, j.SecretEnv = map[string]string{"T": "1"}, map[string]string{"T": "2"}
			s.Jobs = []runtime.Job{j}
		},
		"job upload url": func(s *runtime.Spec) { j := okJob("a"); j.UploadURL = "file:///x"; s.Jobs = []runtime.Job{j} },
		// The test runtime has no tool image.
		"upload without tool image": func(s *runtime.Spec) { j := okJob("a"); j.UploadURL = "http://r/up"; s.Jobs = []runtime.Job{j} },
		"dir escapes":               func(s *runtime.Spec) { s.Services[0].Dir = "../etc" },
		"absolute dir":              func(s *runtime.Spec) { s.Services[0].Dir = "/etc" },
		"same name":                 func(s *runtime.Spec) { s.Services[1].Name = "web" },
		"bad name":                  func(s *runtime.Spec) { s.Services[0].Name = "Web_1" },
		"memory over":               func(s *runtime.Spec) { s.Services[0].MemoryMiB = 4096 },
		"bad env":                   func(s *runtime.Spec) { s.Services[0].Env = map[string]string{"A=B": "x"} },
		"code url":                  func(s *runtime.Spec) { s.CodeURL = "file:///etc/passwd" },
		"port":                      func(s *runtime.Spec) { s.Services[0].Port = 70000 },
		"ready path":                func(s *runtime.Spec) { s.Services[0].ReadyPath = "health" },
	} {
		s := twoServices()
		change(&s)
		if err := r.Ensure(context.Background(), s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNewRejects(t *testing.T) {
	c := fake.NewClientset()
	for name, s := range map[string]Settings{
		"instance":  {Instance: "ABC", RunnerNamespace: "r", CodePort: 8081},
		"namespace": {Instance: testInstance, RunnerNamespace: "Bad_NS", CodePort: 8081},
		"port":      {Instance: testInstance, RunnerNamespace: "r", CodePort: 0},
		"data ns":   {Instance: testInstance, RunnerNamespace: "r", CodePort: 8081, DataNamespace: "Bad_NS"},
		"tool":      {Instance: testInstance, RunnerNamespace: "r", CodePort: 8081, ToolImage: "a b"},
		"gateway":   {Instance: testInstance, RunnerNamespace: "r", CodePort: 8081, GatewayPort: 70000},
		"same port": {Instance: testInstance, RunnerNamespace: "r", CodePort: 8081, GatewayPort: 8081},
	} {
		if _, err := New(c, s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := New(nil, Settings{Instance: testInstance, RunnerNamespace: "r", CodePort: 8081}); err == nil {
		t.Error("nil client accepted")
	}
}

func managedNS(name, instance, task string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("u-" + name), Labels: map[string]string{
		runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelInstance: instance, runtime.LabelTask: task,
	}}}
}

func TestDelete(t *testing.T) {
	ctx := context.Background()
	ns := runtime.Namespace(testInstance, testTask)

	r, _ := newTest(t)
	if gone, err := r.Delete(ctx, ns); err != nil || !gone {
		t.Errorf("missing namespace: gone=%v err=%v", gone, err)
	}

	r, c := newTest(t, managedNS(ns, testInstance, testTask))
	var policy metav1.DeletionPropagation
	c.PrependReactor("delete", "namespaces", func(a k8stesting.Action) (bool, k8sruntime.Object, error) {
		if o := a.(k8stesting.DeleteActionImpl).DeleteOptions.PropagationPolicy; o != nil {
			policy = *o
		}
		return false, nil, nil
	})
	if gone, err := r.Delete(ctx, ns); err != nil || !gone {
		t.Errorf("deleted namespace: gone=%v err=%v", gone, err)
	}
	if policy != metav1.DeletePropagationForeground {
		t.Errorf("propagation = %q", policy)
	}

	// The namespace stays while its finalizers run: not gone yet.
	r, c = newTest(t, managedNS(ns, testInstance, testTask))
	c.PrependReactor("delete", "namespaces", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, nil
	})
	if gone, err := r.Delete(ctx, ns); err != nil || gone {
		t.Errorf("finalizing namespace: gone=%v err=%v", gone, err)
	}

	// Delete answering NotFound (raced with another delete) is success.
	r, c = newTest(t, managedNS(ns, testInstance, testTask))
	c.PrependReactor("delete", "namespaces", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		return true, nil, apierrors.NewNotFound(corev1.Resource("namespaces"), ns)
	})
	gets := 0
	c.PrependReactor("get", "namespaces", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		if gets++; gets > 1 {
			return true, nil, apierrors.NewNotFound(corev1.Resource("namespaces"), ns)
		}
		return false, nil, nil
	})
	if gone, err := r.Delete(ctx, ns); err != nil || !gone {
		t.Errorf("raced delete: gone=%v err=%v", gone, err)
	}

	// Never deletes a namespace without the runner's label.
	r, c = newTest(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}})
	if _, err := r.Delete(ctx, "prod"); err == nil {
		t.Error("unmanaged namespace deleted")
	}
	if _, err := c.CoreV1().Namespaces().Get(ctx, "prod", metav1.GetOptions{}); err != nil {
		t.Errorf("unmanaged namespace gone: %v", err)
	}
}

func TestList(t *testing.T) {
	deleting := managedNS("sl-ab12cd34-b", testInstance, "b")
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	deleting.Finalizers = []string{"kubernetes"}
	r, _ := newTest(t,
		managedNS("sl-ab12cd34-a", testInstance, "a"),
		deleting,
		managedNS("sl-zz99zz99-c", "zz99zz99", "c"),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "sl-ab12cd34-d", Labels: map[string]string{runtime.LabelInstance: testInstance}}},
	)
	got, err := r.List(context.Background(), testInstance)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(got, func(a, b runtime.Found) int { return strings.Compare(a.Namespace, b.Namespace) })
	want := []runtime.Found{{Namespace: "sl-ab12cd34-a", TaskID: "a"}, {Namespace: "sl-ab12cd34-b", TaskID: "b", Deleting: true}}
	if !slices.Equal(got, want) {
		t.Errorf("List = %+v, want %+v", got, want)
	}
	empty, err := r.List(context.Background(), "00000000")
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty List = %#v, %v", empty, err)
	}
}

func pod(name, svc string, st corev1.PodStatus) *corev1.Pod {
	ns := runtime.Namespace(testInstance, testTask)
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{
		runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelService: svc,
	}}, Status: st}
}

func deployment(svc string, available int32, observed int64) *appsv1.Deployment {
	one := int32(1)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: svc, Namespace: runtime.Namespace(testInstance, testTask), Generation: 2,
			Labels: map[string]string{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelService: svc}},
		Spec: appsv1.DeploymentSpec{Replicas: &one},
		Status: appsv1.DeploymentStatus{ObservedGeneration: observed, Replicas: 1, UpdatedReplicas: 1,
			AvailableReplicas: available, UnavailableReplicas: 1 - available},
	}
}

func TestStatus(t *testing.T) {
	ctx := context.Background()
	ns := runtime.Namespace(testInstance, testTask)

	r, _ := newTest(t)
	st, err := r.Status(ctx, ns)
	if err != nil || st.Exists || st.Deleting || st.Ready == nil || st.Problems == nil {
		t.Errorf("missing namespace: %+v, %v", st, err)
	}

	crash := corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}}}
	pull := corev1.ContainerStatus{Name: "app", Image: "nope:1", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}
	errPull := corev1.ContainerStatus{Name: "app", Image: "nope:2", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"}}}
	badName := corev1.ContainerStatus{Name: "app", Image: "Nope:3", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "InvalidImageName"}}}
	oom := corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"}}}
	initFail := corev1.ContainerStatus{Name: "wait-for-rules", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1,
			Message: "trying\nnetwork rules not enforced: 10.43.0.1:443 still reachable after 600 tries"}}}
	codeFail := corev1.ContainerStatus{Name: "code", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Message: "wget: server returned error: HTTP/1.1 404 Not Found"}}}
	healthy := corev1.ContainerStatus{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	initOK := corev1.ContainerStatus{Name: "code", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}}

	r, _ = newTest(t,
		managedNS(ns, testInstance, testTask),
		deployment("web", 1, 2), deployment("api", 0, 2), deployment("old", 1, 1),
		pod("web-1", "web", corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{initOK}, ContainerStatuses: []corev1.ContainerStatus{healthy}}),
		pod("api-1", "api", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{crash}}),
		pod("api-2", "api", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{pull}}),
		pod("api-3", "api", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{errPull}}),
		pod("api-4", "api", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{oom}}),
		pod("api-8", "api", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{badName}}),
		pod("api-5", "api", corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{initFail}}),
		pod("api-6", "api", corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{codeFail}}),
		pod("api-7", "api", corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
			Reason: corev1.PodReasonUnschedulable, Message: "0/1 nodes are available: 1 Insufficient memory."}}}),
	)
	st, err = r.Status(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Exists || st.Deleting || !st.Ready["web"] || st.Ready["api"] || st.Ready["old"] {
		t.Errorf("status = %+v", st)
	}
	want := []string{
		"api: CrashLoopBackOff: exit 1",
		"api: InvalidImageName: Nope:3",
		"api: OOMKilled: out of memory",
		"api: Unschedulable: 0/1 nodes are available: 1 Insufficient memory.",
		"api: init code: exit 1: wget: server returned error: HTTP/1.1 404 Not Found",
		"api: init wait-for-rules: exit 1: network rules not enforced: 10.43.0.1:443 still reachable after 600 tries",
	}
	if !slices.Equal(st.Problems, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(st.Problems, "\n"), strings.Join(want, "\n"))
	}
	// The kubelet retries a refused pull by itself: no reason to fail yet.
	if w := []string{"api: ErrImagePull: nope:2", "api: ImagePullBackOff: nope:1"}; !slices.Equal(st.Waiting, w) {
		t.Errorf("waiting = %v, want %v", st.Waiting, w)
	}

	if st.Unpacking {
		t.Error("unpacking without a running code container")
	}
	fetching := corev1.ContainerStatus{Name: "code", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	r, _ = newTest(t, managedNS(ns, testInstance, testTask), deployment("web", 0, 1),
		pod("web-1", "web", corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{fetching}}))
	if st, err := r.Status(ctx, ns); err != nil || !st.Unpacking {
		t.Errorf("unpacking: %+v, %v", st, err)
	}

	terminating := managedNS(ns, testInstance, testTask)
	terminating.Status.Phase = corev1.NamespaceTerminating
	r, _ = newTest(t, terminating)
	if st, err := r.Status(ctx, ns); err != nil || st.Exists || !st.Deleting {
		t.Errorf("terminating: %+v, %v", st, err)
	}
}

// probeResult makes the fake answer the probe pod's Get with a finished pod.
func probeResult(c *fake.Clientset, phase corev1.PodPhase, exit int32) {
	c.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, k8sruntime.Object, error) {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: a.GetNamespace()}, Status: corev1.PodStatus{Phase: phase,
			ContainerStatuses: []corev1.ContainerStatus{{Name: "probe", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exit}}}}}}
		return true, p, nil
	})
}

func TestCheckIsolation(t *testing.T) {
	ctx := context.Background()
	probeNS := "sl-" + testInstance + "-probe"
	for name, tc := range map[string]struct {
		phase corev1.PodPhase
		exit  int32
		err   string
	}{
		"isolated":     {corev1.PodSucceeded, 0, ""},
		"api reached":  {corev1.PodFailed, 1, "not enforced"},
		"no control":   {corev1.PodFailed, 2, "kube-dns"},
		"other reason": {corev1.PodFailed, 7, "exit 7"},
	} {
		r, c := newTest(t)
		var created *corev1.Pod
		c.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, k8sruntime.Object, error) {
			created = a.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
			return false, nil, nil
		})
		probeResult(c, tc.phase, tc.exit)
		err := r.CheckIsolation(ctx)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.err)
		}
		if _, err := c.CoreV1().Namespaces().Get(ctx, probeNS, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("%s: probe namespace left behind: %v", name, err)
		}
		if created == nil || created.Namespace != probeNS || *created.Spec.AutomountServiceAccountToken ||
			*created.Spec.Containers[0].SecurityContext.AllowPrivilegeEscalation || created.Spec.RestartPolicy != corev1.RestartPolicyNever ||
			envOf(created.Spec.Containers[0])["DNS_HOST"] != "10.43.0.10" {
			t.Errorf("%s: probe pod = %+v", name, created)
		}
	}
}

func TestCheckIsolationCleansUpOnCancel(t *testing.T) {
	r, c := newTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if err := r.CheckIsolation(ctx); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.CoreV1().Namespaces().Get(context.Background(), "sl-"+testInstance+"-probe", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("probe namespace left behind: %v", err)
	}
}
