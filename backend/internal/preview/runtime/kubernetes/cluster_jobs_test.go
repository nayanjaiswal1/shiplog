//go:build cluster

package kubernetes

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	k8s "k8s.io/client-go/kubernetes"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

// receiverScript stands in for the runner's upload endpoint: it takes one
// POST (chunked or not), answers 204 and prints the archive's names.
const receiverScript = `import http.server, io, tarfile
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = b""
        if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
            while True:
                n = int(self.rfile.readline().split(b";")[0], 16)
                if n == 0:
                    self.rfile.readline()
                    break
                body += self.rfile.read(n)
                self.rfile.readline()
        else:
            body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        self.send_response(204)
        self.end_headers()
        with tarfile.open(fileobj=io.BytesIO(body), mode="r:gz") as t:
            for m in t.getmembers():
                print("NAME", m.name, flush=True)
                if m.isdir() and m.mode & 0o700 != 0o700:
                    print("READONLY", m.name, flush=True)
        print("TYPE", self.headers.get("Content-Type"), flush=True)
        print("END", flush=True)
http.server.HTTPServer(("", 8081), H).serve_forever()
`

// testToolImageFor is the upload step's image: SHIPLOG_TEST_TOOL_IMAGE, or a
// public Debian image with sh, GNU tar, gzip and curl like the toolchain's.
func testToolImageFor() string {
	if img := os.Getenv("SHIPLOG_TEST_TOOL_IMAGE"); img != "" {
		return img
	}
	return "buildpack-deps:bookworm-curl"
}

// startReceiver runs receiverScript as a runner pod and returns its URL.
func startReceiver(ctx context.Context, t *testing.T, c k8s.Interface, ns string) string {
	t.Helper()
	f, tr, uid := false, true, int64(1000)
	if _, err := c.CoreV1().Pods(ns).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "upload", Labels: testRunnerLabels("upload")},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: &f,
			SecurityContext:              &corev1.PodSecurityContext{RunAsNonRoot: &tr, RunAsUser: &uid},
			Containers: []corev1.Container{{
				Name: "receiver", Image: "python:3.13-alpine",
				Command:         []string{"python3", "-u", "-c", receiverScript},
				SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &f},
				ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{
					TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(codePort)}}, PeriodSeconds: 1},
			}},
		},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create receiver pod: %v", err)
	}
	if _, err := c.CoreV1().Services(ns).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "upload"},
		Spec: corev1.ServiceSpec{Selector: testRunnerLabels("upload"), Ports: []corev1.ServicePort{
			{Port: codePort, TargetPort: intstr.FromInt32(codePort)}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create receiver service: %v", err)
	}
	podReady(ctx, t, c, ns, "upload")
	return fmt.Sprintf("http://upload.%s.svc:%d/prepared/upload", ns, codePort)
}

// waitJob waits until the Job has finished and returns its status.
func waitJob(ctx context.Context, t *testing.T, r *Runtime, ns, name string) runtime.JobStatus {
	t.Helper()
	var st runtime.JobStatus
	eventually(ctx, t, "job "+name+" finished", func() (bool, error) {
		s, err := r.Status(ctx, ns)
		if err != nil {
			return false, err
		}
		if len(s.Problems) > 0 {
			return false, fmt.Errorf("problems: %s", strings.Join(s.Problems, "; "))
		}
		st = s.Jobs[name]
		return st.Done || st.Failed, nil
	})
	return st
}

func clusterTask(t *testing.T, instance, codeURL string) runtime.Spec {
	t.Helper()
	taskID := "7a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	return runtime.Spec{
		Instance:  instance,
		TaskID:    taskID,
		Namespace: runtime.Namespace(instance, taskID),
		CodeURL:   codeURL,
		Limits:    runtime.Limits{MemoryMiB: 1024, CPUMilli: 1000, Pods: 20, DiskMiB: 2048},
	}
}

func cleanupTask(t *testing.T, r *Runtime, ns string) {
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, _ = r.Delete(ctx, ns)
	})
}

func TestClusterJobs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	c := clusterClient(t)
	instance := randomInstance(t)
	runnerNS := "slt-" + instance + "-runner"
	codeURL := startCodeServer(ctx, t, c, runnerNS)
	uploadURL := startReceiver(ctx, t, c, runnerNS)

	r, err := New(c, Settings{Instance: instance, RunnerNamespace: runnerNS, CodePort: codePort, ToolImage: testToolImageFor()})
	if err != nil {
		t.Fatal(err)
	}
	spec := clusterTask(t, instance, codeURL)
	cleanupTask(t, r, spec.Namespace)
	secretJob := runtime.Job{
		Name: "secret", Image: DefaultHelperImage, MemoryMiB: 64, TimeoutSecs: 300,
		Run:       `test "$TOKEN" = s3cret-value; test -f /code/index.html; echo ok`,
		SecretEnv: map[string]string{"TOKEN": "s3cret-value"},
	}
	failJob := runtime.Job{
		Name: "fail", Image: DefaultHelperImage, MemoryMiB: 64, TimeoutSecs: 300,
		Run: `echo "boom: the config is missing"; exit 3`,
	}
	uploadJob := runtime.Job{
		Name: "prep", Image: DefaultHelperImage, MemoryMiB: 128, TimeoutSecs: 300, UploadURL: uploadURL,
		Run: `echo new > /code/new.txt; echo changed > /code/index.html; mkdir -p "$HOME/.cache"; echo c > "$HOME/.cache/x"; mkdir -p "$HOME/go/mod"; echo m > "$HOME/go/mod/m"; chmod 555 "$HOME/go/mod"`,
	}
	spec.Jobs = []runtime.Job{secretJob, failJob, uploadJob}
	for range 2 {
		if err := r.Ensure(ctx, spec); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
	}

	if st := waitJob(ctx, t, r, spec.Namespace, "secret"); !st.Done {
		t.Errorf("secret job: %+v", st)
	}
	if st := waitJob(ctx, t, r, spec.Namespace, "fail"); !st.Failed || !strings.Contains(st.Message, "boom: the config is missing") {
		t.Errorf("failing job: %+v", st)
	}

	// Only the container that runs Run gets the Secret.
	j, err := c.BatchV1().Jobs(spec.Namespace).Get(ctx, "secret", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ctr := range append(slices.Clone(j.Spec.Template.Spec.InitContainers), j.Spec.Template.Spec.Containers...) {
		refs := 0
		for _, e := range ctr.Env {
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				refs++
			}
		}
		if (ctr.Name == "run") != (refs == 1) {
			t.Errorf("container %s has %d secret refs", ctr.Name, refs)
		}
	}

	// The upload holds what Run added, not the code archive's files.
	if st := waitJob(ctx, t, r, spec.Namespace, "prep"); !st.Done {
		t.Fatalf("upload job: %+v", st)
	}
	var logs string
	eventually(ctx, t, "upload received", func() (bool, error) {
		b, err := c.CoreV1().Pods(runnerNS).GetLogs("upload", &corev1.PodLogOptions{}).DoRaw(ctx)
		logs = string(b)
		return strings.Contains(logs, "END"), err
	})
	names := map[string]bool{}
	for _, line := range strings.Split(logs, "\n") {
		if n, ok := strings.CutPrefix(line, "NAME "); ok {
			names[strings.TrimSuffix(n, "/")] = true
		}
	}
	if !names["code/new.txt"] || !names["home/.cache/x"] || !names["home/go/mod/m"] || strings.Contains(logs, "READONLY") || names["code/index.html"] || !strings.Contains(logs, "TYPE application/gzip") {
		t.Errorf("upload archive:\n%s", logs)
	}

	// A Job dropped from the Spec goes, and its Secret with it.
	spec.Jobs = []runtime.Job{failJob, uploadJob}
	if err := r.Ensure(ctx, spec); err != nil {
		t.Fatal(err)
	}
	eventually(ctx, t, "dropped job gone", func() (bool, error) {
		_, err := c.BatchV1().Jobs(spec.Namespace).Get(ctx, "secret", metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	if _, err := c.CoreV1().Secrets(spec.Namespace).Get(ctx, "secret", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("secret of the dropped job: %v", err)
	}
}

func TestClusterNoCodeAndData(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	c := clusterClient(t)
	instance := randomInstance(t)
	runnerNS := "slt-" + instance + "-runner"
	codeURL := startCodeServer(ctx, t, c, runnerNS)

	// A fake data namespace: one data pod listening on 5432 and 8080.
	dataNS := "slt-" + instance + "-data"
	if _, err := c.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: dataNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create data namespace: %v", err)
	}
	t.Cleanup(func() { _ = c.CoreV1().Namespaces().Delete(context.Background(), dataNS, metav1.DeleteOptions{}) })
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
	if _, err := c.CoreV1().Pods(dataNS).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Labels: map[string]string{labelDataPart: dataPartOf}},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: &f,
			SecurityContext:              &corev1.PodSecurityContext{RunAsNonRoot: &tr, RunAsUser: &uid},
			Containers:                   []corev1.Container{listen(5432), listen(8080)},
		},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create data pod: %v", err)
	}
	dataIP := podReady(ctx, t, c, dataNS, "data").Status.PodIP

	r, err := New(c, Settings{Instance: instance, RunnerNamespace: runnerNS, CodePort: codePort, DataNamespace: dataNS})
	if err != nil {
		t.Fatal(err)
	}
	spec := clusterTask(t, instance, codeURL)
	cleanupTask(t, r, spec.Namespace)
	spec.Services = []runtime.Service{{
		Name: "redis", Image: "redis:7-alpine", NoCode: true, Port: 6379, ReadySecs: 180, MemoryMiB: 128,
		Run: "redis-server --save '' --appendonly no --maxmemory 64mb --maxmemory-policy allkeys-lru --protected-mode no",
	}}
	if err := r.Ensure(ctx, spec); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	eventually(ctx, t, "redis ready", func() (bool, error) {
		st, err := r.Status(ctx, spec.Namespace)
		if err != nil {
			return false, err
		}
		if len(st.Problems) > 0 {
			return false, fmt.Errorf("problems: %s", strings.Join(st.Problems, "; "))
		}
		return st.Ready["redis"], nil
	})

	api, err := r.apiAddress(ctx)
	if err != nil {
		t.Fatal(err)
	}
	logs, ok := runPod(ctx, t, c, spec.Namespace, "data-check", waitForRulesScript+`
nc -z -w 3 "$DATA_IP" 5432 </dev/null || { echo "FAIL data 5432 not reachable"; exit 1; }
if nc -z -w 3 "$DATA_IP" 8080 </dev/null; then echo "FAIL data 8080 reachable"; exit 1; fi
echo PASS`, "API_HOST", api.Host, "API_PORT", fmt.Sprint(api.Port), "MAX_TRIES", "300", "DATA_IP", dataIP)
	if !ok || !strings.Contains(logs, "PASS") {
		t.Fatalf("data egress check failed:\n%s", logs)
	}
}
