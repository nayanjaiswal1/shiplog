//go:build cluster

// Real-cluster tests: go test -tags=cluster ./internal/preview/... with
// KUBECONFIG pointing at a throwaway k3s (CI starts one with k3d). They need
// cluster-admin, a NetworkPolicy-enforcing CNI and internet access.
package kubernetes

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	k8s "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const (
	codePort  = 8081
	pageBody  = "hello from shiplog"
	nginxRun  = "nginxinc/nginx-unprivileged:1.27-alpine"
	nginxConf = `cat > /tmp/nginx.conf <<'EOF'
pid /tmp/nginx.pid;
events {}
http {
  client_body_temp_path /tmp/client;
  proxy_temp_path /tmp/proxy;
  fastcgi_temp_path /tmp/fastcgi;
  uwsgi_temp_path /tmp/uwsgi;
  scgi_temp_path /tmp/scgi;
  access_log /dev/stdout;
  server { listen 8080; root /code; }
}
EOF
exec nginx -e /dev/stderr -c /tmp/nginx.conf -g 'daemon off;'`
)

func clusterClient(t *testing.T) k8s.Interface {
	t.Helper()
	path := os.Getenv("KUBECONFIG")
	if path == "" {
		t.Fatal("KUBECONFIG is not set")
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatalf("kubeconfig: %v", err)
	}
	c, err := k8s.NewForConfig(cfg)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return c
}

func randomInstance(t *testing.T) string {
	t.Helper()
	const letters = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	return string(b)
}

// codeTarball is a repo archive like GitHub's: one top-level folder.
func codeTarball(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range []*tar.Header{
		{Name: "owner-repo-abc123/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "owner-repo-abc123/index.html", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(pageBody))},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(pageBody)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// startCodeServer stands in for the runner's code server: a pod with the
// runner's label in a test runner namespace, serving the tarball.
func startCodeServer(ctx context.Context, t *testing.T, c k8s.Interface, ns string) string {
	t.Helper()
	if _, err := c.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create runner namespace: %v", err)
	}
	t.Cleanup(func() {
		_ = c.CoreV1().Namespaces().Delete(context.Background(), ns, metav1.DeleteOptions{})
	})
	if _, err := c.CoreV1().ConfigMaps(ns).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "code"},
		BinaryData: map[string][]byte{"code.tar.gz": codeTarball(t)},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create code configmap: %v", err)
	}
	f, tr, uid := false, true, int64(1000)
	if _, err := c.CoreV1().Pods(ns).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "code", Labels: testRunnerLabels("code")},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: &f,
			SecurityContext:              &corev1.PodSecurityContext{RunAsNonRoot: &tr, RunAsUser: &uid},
			Containers: []corev1.Container{{
				Name: "httpd", Image: DefaultHelperImage,
				Command:         []string{"httpd", "-f", "-p", fmt.Sprint(codePort), "-h", "/srv"},
				SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &f},
				VolumeMounts:    []corev1.VolumeMount{{Name: "code", MountPath: "/srv"}},
				ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{
					TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(codePort)}}, PeriodSeconds: 1},
			}},
			Volumes: []corev1.Volume{{Name: "code", VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "code"}}}}},
		},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create code pod: %v", err)
	}
	if _, err := c.CoreV1().Services(ns).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "code"},
		Spec: corev1.ServiceSpec{Selector: testRunnerLabels("code"), Ports: []corev1.ServicePort{
			{Port: codePort, TargetPort: intstr.FromInt32(codePort)}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create code service: %v", err)
	}
	podReady(ctx, t, c, ns, "code")
	return fmt.Sprintf("http://code.%s.svc:%d/code.tar.gz", ns, codePort)
}

// testRunnerLabels are the runner's pod labels (task pods may reach them on
// codePort) plus a role, so each test Service selects one pod.
func testRunnerLabels(role string) map[string]string {
	l := map[string]string{"shiplog-test": role}
	for k, v := range DefaultRunnerLabels {
		l[k] = v
	}
	return l
}

// podReady waits until the pod is ready and returns it.
func podReady(ctx context.Context, t *testing.T, c k8s.Interface, ns, name string) *corev1.Pod {
	t.Helper()
	var pod *corev1.Pod
	eventually(ctx, t, "pod "+name+" ready", func() (bool, error) {
		p, err := c.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		pod = p
		for _, cond := range p.Status.Conditions {
			if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
				return true, nil
			}
		}
		return false, nil
	})
	return pod
}

func eventually(ctx context.Context, t *testing.T, what string, f func() (bool, error)) {
	t.Helper()
	for {
		ok, err := f()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s: %v", what, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

// runPod runs a hardened busybox pod to completion and returns its logs
// and whether it succeeded.
func runPod(ctx context.Context, t *testing.T, c k8s.Interface, ns, name, script string, env ...string) (string, bool) {
	t.Helper()
	ac := probePodAC(ns, map[string]string{"test": name}, DefaultHelperImage, hostPort{}, hostPort{})
	p, err := fromAC[corev1.Pod](ac)
	if err != nil {
		t.Fatal(err)
	}
	p.Name = name
	ctr := &p.Spec.Containers[0]
	ctr.Name, ctr.Command, ctr.Env = "check", []string{"sh", "-c", script}, nil
	for i := 0; i+1 < len(env); i += 2 {
		ctr.Env = append(ctr.Env, corev1.EnvVar{Name: env[i], Value: env[i+1]})
	}
	makeRoom(ctx, t, c, ns, p)
	if _, err := c.CoreV1().Pods(ns).Create(ctx, p, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create pod %s: %v", name, err)
	}
	var phase corev1.PodPhase
	eventually(ctx, t, "pod "+name+" finished", func() (bool, error) {
		got, err := c.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		phase = got.Status.Phase
		return phase == corev1.PodSucceeded || phase == corev1.PodFailed, nil
	})
	logs, err := c.CoreV1().Pods(ns).GetLogs(name, &corev1.PodLogOptions{}).DoRaw(ctx)
	if err != nil {
		t.Fatalf("logs of %s: %v", name, err)
	}
	return string(logs), phase == corev1.PodSucceeded
}

func TestClusterTaskLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	c := clusterClient(t)
	instance := randomInstance(t)
	runnerNS := "slt-" + instance + "-runner"
	codeURL := startCodeServer(ctx, t, c, runnerNS)

	r, err := New(c, Settings{Instance: instance, RunnerNamespace: runnerNS, CodePort: codePort})
	if err != nil {
		t.Fatal(err)
	}
	taskID := "6f1c2d3e-4a5b-4c6d-8e9f-0a1b2c3d4e5f"
	spec := runtime.Spec{
		Instance:  instance,
		TaskID:    taskID,
		Namespace: runtime.Namespace(instance, taskID),
		CodeURL:   codeURL,
		Limits:    runtime.Limits{MemoryMiB: 1024, CPUMilli: 1000, Pods: 20, DiskMiB: 2048},
		Services: []runtime.Service{{
			Name: "web", Image: nginxRun, Run: nginxConf, Port: 8080,
			ReadyPath: "/index.html", ReadySecs: 180, MemoryMiB: 256,
		}},
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		_, _ = r.Delete(cctx, spec.Namespace)
	})

	for range 2 {
		if err := r.Ensure(ctx, spec); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
	}
	eventually(ctx, t, "web ready", func() (bool, error) {
		st, err := r.Status(ctx, spec.Namespace)
		if err != nil {
			return false, err
		}
		if len(st.Problems) > 0 {
			return false, fmt.Errorf("problems: %s", strings.Join(st.Problems, "; "))
		}
		return st.Ready["web"], nil
	})

	api, err := r.apiAddress(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The pod first waits for the rules like a task pod, then checks.
	logs, ok := runPod(ctx, t, c, spec.Namespace, "net-check", waitForRulesScript+`
if nc -z -w 3 "$API_HOST" "$API_PORT" </dev/null; then echo "FAIL api reachable"; exit 1; fi
nslookup example.com >/dev/null 2>&1 || { echo "FAIL dns"; exit 1; }
nc -z -w 5 1.1.1.1 443 </dev/null || { echo "FAIL internet"; exit 1; }
wget -q -O - "http://web:8080/index.html" | grep -q "`+pageBody+`" || { echo "FAIL same namespace"; exit 1; }
echo PASS`, "API_HOST", api.Host, "API_PORT", fmt.Sprint(api.Port), "MAX_TRIES", "300")
	if !ok || !strings.Contains(logs, "PASS") {
		t.Fatalf("network check failed:\n%s", logs)
	}

	// Pod Security refuses a privileged pod in the task namespace.
	priv := true
	_, err = c.CoreV1().Pods(spec.Namespace).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "privileged"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "x", Image: DefaultHelperImage, Command: []string{"true"},
			SecurityContext: &corev1.SecurityContext{Privileged: &priv},
		}}},
	}, metav1.CreateOptions{})
	if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "PodSecurity") {
		t.Fatalf("privileged pod: err = %v, want a PodSecurity refusal", err)
	}

	found, err := r.List(ctx, instance)
	if err != nil || len(found) != 1 || found[0].Namespace != spec.Namespace || found[0].TaskID != taskID {
		t.Fatalf("List = %+v, %v", found, err)
	}

	eventually(ctx, t, "namespace gone", func() (bool, error) { return r.Delete(ctx, spec.Namespace) })
	if _, err := c.CoreV1().Namespaces().Get(ctx, spec.Namespace, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("namespace still there: %v", err)
	}
	if st, err := r.Status(ctx, spec.Namespace); err != nil || st.Exists {
		t.Fatalf("status after delete: %+v, %v", st, err)
	}
}

func TestClusterCheckIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c := clusterClient(t)
	instance := randomInstance(t)
	r, err := New(c, Settings{Instance: instance, RunnerNamespace: "slt-" + instance + "-runner", CodePort: codePort})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CheckIsolation(ctx); err != nil {
		t.Fatalf("CheckIsolation: %v", err)
	}
	probe := "sl-" + instance + "-probe"
	eventually(ctx, t, "probe namespace gone", func() (bool, error) {
		_, err := c.CoreV1().Namespaces().Get(ctx, probe, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
}

// makeRoom grows a task namespace's quota by what check pod p needs: the
// runner gives the whole quota to the task's own pods, so a pod the test
// adds would not fit. The test acts as the cluster admin here.
func makeRoom(ctx context.Context, t *testing.T, c k8s.Interface, ns string, p *corev1.Pod) {
	t.Helper()
	q, err := c.CoreV1().ResourceQuotas(ns).Get(ctx, quotaName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		t.Fatalf("read quota: %v", err)
	}
	add := func(name corev1.ResourceName, v resource.Quantity) {
		if cur, ok := q.Spec.Hard[name]; ok {
			cur.Add(v)
			q.Spec.Hard[name] = cur
		}
	}
	add(corev1.ResourcePods, resource.MustParse("1"))
	for _, ctr := range append(append([]corev1.Container{}, p.Spec.InitContainers...), p.Spec.Containers...) {
		for n, v := range ctr.Resources.Limits {
			add(corev1.ResourceName("limits."+string(n)), v)
		}
		for n, v := range ctr.Resources.Requests {
			add(corev1.ResourceName("requests."+string(n)), v)
		}
	}
	if _, err := c.CoreV1().ResourceQuotas(ns).Update(ctx, q, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("grow quota: %v", err)
	}
	// Admission checks status.hard, which the quota controller copies from
	// the spec a moment later.
	eventually(ctx, t, "quota grown in "+ns, func() (bool, error) {
		got, err := c.CoreV1().ResourceQuotas(ns).Get(ctx, quotaName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		for n, v := range q.Spec.Hard {
			if h, ok := got.Status.Hard[n]; !ok || h.Cmp(v) != 0 {
				return false, nil
			}
		}
		return true, nil
	})
}
