package kubernetes

import (
	"context"
	"maps"
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const testGatewayPort = 8083

func agentService() runtime.Service {
	return runtime.Service{Name: "shiplog-agent", Image: "ghcr.io/x/agent:1", Run: "exec sleep infinity", Port: 0,
		PersistentHome: true, MemoryMiB: 256, Env: map[string]string{"ANTHROPIC_BASE_URL": "http://r:8083"}}
}

func TestEnsureCodeVolumeAndAgent(t *testing.T) {
	r, c := newTestWith(t, Settings{Instance: testInstance, RunnerNamespace: "shiplog-runner", CodePort: 8081,
		GatewayPort: testGatewayPort, StorageClass: "local-path", ToolImage: testToolImage})
	ctx := context.Background()
	s := twoServices()
	s.PreparedURL = preparedURL
	s.Services = append(s.Services, agentService())
	s.Jobs = []runtime.Job{okJob("pgtpl-0123456789ab")}
	for range 2 { // the claim exists the second time
		if err := r.Ensure(ctx, s); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
	}

	pvc, err := c.CoreV1().PersistentVolumeClaims(s.Namespace).Get(ctx, "code", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	size := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	if pvc.Labels[runtime.LabelTask] != testTask || pvc.Labels[runtime.LabelManagedBy] != runtime.ManagedBy ||
		pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != "local-path" ||
		!slices.Equal(pvc.Spec.AccessModes, []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}) || size.Cmp(q("2Gi")) != 0 {
		t.Errorf("claim = %+v", pvc)
	}

	// Port 0: a Deployment without ports or probes, no Service object.
	if _, err := c.CoreV1().Services(s.Namespace).Get(ctx, "shiplog-agent", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("agent has a Service: %v", err)
	}
	for _, svc := range s.Services {
		d, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, svc.Name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		checkDeployment(t, d, svc)
		if got := envOf(d.Spec.Template.Spec.InitContainers[1])["PREPARED_URL"]; got != preparedURL {
			t.Errorf("%s: PREPARED_URL = %q", svc.Name, got)
		}
	}

	// Jobs keep their own code emptyDir and the 1b script, never the claim.
	j := getJob(t, c, s, "pgtpl-0123456789ab").Spec.Template.Spec
	for _, v := range j.Volumes {
		if v.PersistentVolumeClaim != nil || v.EmptyDir == nil {
			t.Errorf("job volume %s = %+v", v.Name, v.VolumeSource)
		}
	}
	if j.InitContainers[1].Command[2] != codeScript {
		t.Errorf("job code script = %q", j.InitContainers[1].Command[2])
	}

	// The runner rule also opens the gateway port.
	np, err := c.NetworkingV1().NetworkPolicies(s.Namespace).Get(ctx, "default", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ports := []int32{}
	for _, p := range np.Spec.Egress[1].Ports {
		ports = append(ports, p.Port.IntVal)
	}
	if !slices.Equal(ports, []int32{8081, testGatewayPort}) {
		t.Errorf("runner egress ports = %v", ports)
	}

	// A service that drops its port loses its Service object.
	s.Services[1].Port, s.Services[1].ReadySecs = 0, 0
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CoreV1().Services(s.Namespace).Get(ctx, "api", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("api Service kept after port 0: %v", err)
	}
	if _, err := c.CoreV1().Services(s.Namespace).Get(ctx, "web", metav1.GetOptions{}); err != nil {
		t.Errorf("web Service: %v", err)
	}
}

func TestEnsureRejectsPortless(t *testing.T) {
	r, _ := newTest(t)
	for name, change := range map[string]func(*runtime.Spec){
		"ready path without port":   func(s *runtime.Spec) { s.Services[1].Port = 0; s.Services[1].ReadyPath = "/" },
		"persistent home, no code":  func(s *runtime.Spec) { s.Services[1].PersistentHome = true; s.Services[1].NoCode = true },
		"ready timeout with a port": func(s *runtime.Spec) { s.Services[1].ReadySecs = 0 },
		"negative port":             func(s *runtime.Spec) { s.Services[1].Port = -1 },
	} {
		s := twoServices()
		change(&s)
		if err := r.Ensure(context.Background(), s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// portlessDeployment is a Port 0 service's Deployment as the cluster holds
// it, its status claiming nothing is available.
func portlessDeployment(svc string) *appsv1.Deployment {
	d := deployment(svc, 0, 2)
	d.Spec.Template.Spec.Containers = []corev1.Container{{Name: "app"}}
	return d
}

func TestStatusPortless(t *testing.T) {
	ctx := context.Background()
	ns := runtime.Namespace(testInstance, testTask)
	running := func(ready bool) corev1.PodStatus {
		return corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", Ready: ready, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}
	}
	gone := pod("c-1", "c", running(true))
	now := metav1.Now()
	gone.DeletionTimestamp, gone.Finalizers = &now, []string{"x"}
	r, _ := newTest(t, managedNS(ns, testInstance, testTask),
		portlessDeployment("a"), portlessDeployment("b"), portlessDeployment("c"), portlessDeployment("d"),
		pod("a-1", "a", running(true)),
		pod("b-1", "b", running(false)),
		gone,
		pod("d-1", "d", corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: true,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}}}}),
	)
	st, err := r.Status(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"a": true, "b": false, "c": false, "d": false}; !maps.Equal(st.Ready, want) {
		t.Errorf("ready = %v, want %v", st.Ready, want)
	}
}
