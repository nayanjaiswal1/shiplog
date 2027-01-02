//go:build cluster

package kubernetes

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const (
	gatewayPort = 8083
	healthPort  = 8082 // the runner's health port: never reachable from a task
)

func clusterConfig(t *testing.T) *rest.Config {
	t.Helper()
	cfg, err := clientcmd.BuildConfigFromFlags("", os.Getenv("KUBECONFIG"))
	if err != nil {
		t.Fatalf("kubeconfig: %v", err)
	}
	return cfg
}

// startGateway stands in for the runner's gateway and health ports: one
// runner-labelled pod listening on both.
func startGateway(ctx context.Context, t *testing.T, c k8s.Interface, ns string) string {
	t.Helper()
	f, tr, uid := false, true, int64(1000)
	listen := func(port int) corev1.Container {
		return corev1.Container{
			Name: fmt.Sprint("p", port), Image: DefaultHelperImage,
			Command:         []string{"httpd", "-f", "-p", fmt.Sprint(port)},
			SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &f},
			ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{
				TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt(port)}}, PeriodSeconds: 1},
		}
	}
	if _, err := c.CoreV1().Pods(ns).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "gateway", Labels: testRunnerLabels("gateway")},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: &f,
			SecurityContext:              &corev1.PodSecurityContext{RunAsNonRoot: &tr, RunAsUser: &uid},
			Containers:                   []corev1.Container{listen(gatewayPort), listen(healthPort)},
		},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create gateway pod: %v", err)
	}
	return podReady(ctx, t, c, ns, "gateway").Status.PodIP
}

// execOut runs a command in the service's app container.
func execOut(ctx context.Context, t *testing.T, r *Runtime, ns, svc string, cmd ...string) (string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code, err := r.Exec(ctx, ns, svc, runtime.Exec{Command: cmd, Stdout: &out, Stderr: &errb})
	if err != nil {
		t.Fatalf("exec %v in %s: %v (stderr %s)", cmd, svc, err, errb.String())
	}
	return out.String(), code
}

func waitReady(ctx context.Context, t *testing.T, r *Runtime, ns string, names ...string) {
	t.Helper()
	eventually(ctx, t, strings.Join(names, ", ")+" ready", func() (bool, error) {
		st, err := r.Status(ctx, ns)
		if err != nil {
			return false, err
		}
		if len(st.Problems) > 0 {
			return false, fmt.Errorf("problems: %s", strings.Join(st.Problems, "; "))
		}
		for _, n := range names {
			if !st.Ready[n] {
				return false, nil
			}
		}
		return true, nil
	})
}

// runningPod is the service's running pod, not being deleted.
func runningPod(ctx context.Context, t *testing.T, c k8s.Interface, ns, svc string) corev1.Pod {
	t.Helper()
	var pod corev1.Pod
	eventually(ctx, t, svc+" pod running", func() (bool, error) {
		pods, err := c.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: runtime.LabelService + "=" + svc})
		if err != nil {
			return false, err
		}
		for _, p := range pods.Items {
			if p.Status.Phase == corev1.PodRunning && p.DeletionTimestamp == nil {
				pod = p
				return true, nil
			}
		}
		return false, nil
	})
	return pod
}

func TestClusterCodeVolumeAndAgent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	c := clusterClient(t)
	instance := randomInstance(t)
	runnerNS := "slt-" + instance + "-runner"
	codeURL := startCodeServer(ctx, t, c, runnerNS)
	gwIP := startGateway(ctx, t, c, runnerNS)

	r, err := New(c, Settings{Instance: instance, RunnerNamespace: runnerNS, CodePort: codePort,
		GatewayPort: gatewayPort, RESTConfig: clusterConfig(t)})
	if err != nil {
		t.Fatal(err)
	}
	spec := clusterTask(t, instance, codeURL)
	cleanupTask(t, r, spec.Namespace)
	spec.Services = []runtime.Service{
		{Name: "agent", Image: DefaultHelperImage, Run: "exec sleep 1000000", PersistentHome: true, MemoryMiB: 64},
		{Name: "web", Image: nginxRun, Run: nginxConf, Port: 8080, ReadyPath: "/index.html", ReadySecs: 180, MemoryMiB: 128},
	}
	if err := r.Ensure(ctx, spec); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	waitReady(ctx, t, r, spec.Namespace, "agent", "web")

	// Both pods unpacked the code once into the shared volume; a file the
	// agent writes is served by web.
	if out, code := execOut(ctx, t, r, spec.Namespace, "agent", "cat", "/code/index.html"); code != 0 || out != pageBody {
		t.Fatalf("agent /code/index.html = %q, exit %d", out, code)
	}
	if _, code := execOut(ctx, t, r, spec.Namespace, "agent", "sh", "-c", "echo shared > /code/shared.txt && echo kept > $HOME/kept.txt"); code != 0 {
		t.Fatalf("write files: exit %d", code)
	}
	if out, code := execOut(ctx, t, r, spec.Namespace, "web", "cat", "/code/shared.txt"); code != 0 || out != "shared\n" {
		t.Fatalf("web sees %q, exit %d", out, code)
	}

	// Exec: stdout and exit codes; kill -TERM -1 spares PID 1.
	if out, code := execOut(ctx, t, r, spec.Namespace, "agent", "sh", "-c", "echo out; exit 3"); code != 3 || out != "out\n" {
		t.Fatalf("exec = %q, exit %d, want out and 3", out, code)
	}
	before := runningPod(ctx, t, c, spec.Namespace, "agent")
	_, _ = execOut(ctx, t, r, spec.Namespace, "agent", "sh", "-c", "sleep 300 & kill -TERM -1; true")
	if _, code := execOut(ctx, t, r, spec.Namespace, "agent", "true"); code != 0 {
		t.Fatalf("exec after kill -TERM -1: exit %d", code)
	}
	after, err := c.CoreV1().Pods(spec.Namespace).Get(ctx, before.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if n := after.Status.ContainerStatuses[0].RestartCount; n != before.Status.ContainerStatuses[0].RestartCount {
		t.Fatalf("kill -TERM -1 restarted the app container (%d restarts)", n)
	}

	// A new pod keeps the /code edit and the persistent home, and code is
	// not unpacked again.
	if err := c.CoreV1().Pods(spec.Namespace).Delete(ctx, before.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(ctx, t, "agent replaced", func() (bool, error) {
		return runningPod(ctx, t, c, spec.Namespace, "agent").Name != before.Name, nil
	})
	waitReady(ctx, t, r, spec.Namespace, "agent")
	if out, code := execOut(ctx, t, r, spec.Namespace, "agent", "sh", "-c", "cat /code/shared.txt $HOME/kept.txt"); code != 0 || out != "shared\nkept\n" {
		t.Fatalf("after restart = %q, exit %d", out, code)
	}

	// The task reaches the gateway port of the runner pods, not the health port.
	api, err := r.apiAddress(ctx)
	if err != nil {
		t.Fatal(err)
	}
	logs, ok := runPod(ctx, t, c, spec.Namespace, "gateway-check", waitForRulesScript+`
nc -z -w 3 "$GW_IP" `+fmt.Sprint(gatewayPort)+` </dev/null || { echo "FAIL gateway port not reachable"; exit 1; }
if nc -z -w 3 "$GW_IP" `+fmt.Sprint(healthPort)+` </dev/null; then echo "FAIL health port reachable"; exit 1; fi
echo PASS`, "API_HOST", api.Host, "API_PORT", fmt.Sprint(api.Port), "MAX_TRIES", "300", "GW_IP", gwIP)
	if !ok || !strings.Contains(logs, "PASS") {
		t.Fatalf("gateway egress check failed:\n%s", logs)
	}

	// The quota holds one claim: a second one is refused.
	extra := codeClaim(spec.Namespace, nil, spec.Limits, "")
	extra.Name = "extra"
	_, err = c.CoreV1().PersistentVolumeClaims(spec.Namespace).Create(ctx, extra, metav1.CreateOptions{})
	if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "exceeded quota") {
		t.Fatalf("second claim: err = %v, want a quota refusal", err)
	}
}
