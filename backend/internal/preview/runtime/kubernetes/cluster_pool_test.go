//go:build cluster

package kubernetes

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	k8s "k8s.io/client-go/kubernetes"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const clusterProject = "3c2b1a09-8f7e-4d6c-9b5a-493827161504"

func clusterAgent() runtime.Service {
	return runtime.Service{Name: "agent", Image: DefaultHelperImage, Run: "exec sleep 1000000", PersistentHome: true, MemoryMiB: 64}
}

// nsLabels returns the namespace's task and pool labels.
func nsLabels(ctx context.Context, t *testing.T, c k8s.Interface, ns string) (task, pool string) {
	t.Helper()
	n, err := c.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return n.Labels[runtime.LabelTask], n.Labels[runtime.LabelPool]
}

// A waiting workspace is taken by a task: labels swapped on the namespace
// and its objects, the Deployment and code volume kept, the code refilled
// in place at the task's commit. Asleep then scales the agent to zero and
// back with the volume's files intact.
func TestClusterPoolTakeAndAsleep(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	c := clusterClient(t)
	instance := randomInstance(t)
	runnerNS := "slt-" + instance + "-runner"
	codeURL := startCodeServer(ctx, t, c, runnerNS)

	r, err := New(c, Settings{Instance: instance, RunnerNamespace: runnerNS, CodePort: codePort, RESTConfig: clusterConfig(t)})
	if err != nil {
		t.Fatal(err)
	}
	ns := runtime.PoolNamespace(instance)
	cleanupTask(t, r, ns)
	pool := runtime.Spec{
		Instance: instance, Pool: clusterProject, Namespace: ns, CodeURL: codeURL, CodeVersion: "base1",
		Limits:   runtime.Limits{MemoryMiB: 1024, CPUMilli: 1000, Pods: 20, DiskMiB: 2048},
		Services: []runtime.Service{clusterAgent()},
	}
	if err := r.Ensure(ctx, pool); err != nil {
		t.Fatalf("Ensure pool: %v", err)
	}
	waitReady(ctx, t, r, ns, "agent")
	if task, p := nsLabels(ctx, t, c, ns); task != "" || p != clusterProject {
		t.Fatalf("pool labels: task %q pool %q", task, p)
	}
	if _, code := execOut(ctx, t, r, ns, "agent", "sh", "-c", "echo old > /code/pool.txt"); code != 0 {
		t.Fatalf("write: exit %d", code)
	}
	dep, err := c.AppsV1().Deployments(ns).Get(ctx, "agent", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pvc, err := c.CoreV1().PersistentVolumeClaims(ns).Get(ctx, claimName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}

	taskID := "7a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	take := pool
	take.Pool, take.TaskID, take.CodeVersion = "", taskID, "head2"
	agent := clusterAgent()
	agent.Env = map[string]string{"SHIPLOG_TASK": taskID}
	take.Services = []runtime.Service{agent}
	if err := r.Ensure(ctx, take); err != nil {
		t.Fatalf("Ensure take: %v", err)
	}
	if task, p := nsLabels(ctx, t, c, ns); task != taskID || p != "" {
		t.Fatalf("taken labels: task %q pool %q", task, p)
	}
	waitReady(ctx, t, r, ns, "agent")
	dep2, err := c.AppsV1().Deployments(ns).Get(ctx, "agent", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pvc2, err := c.CoreV1().PersistentVolumeClaims(ns).Get(ctx, claimName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if dep2.UID != dep.UID || pvc2.UID != pvc.UID {
		t.Fatal("taking replaced the Deployment or the code volume")
	}
	for kind, l := range map[string]map[string]string{"deployment": dep2.Labels, "claim": pvc2.Labels} {
		if l[runtime.LabelTask] != taskID || l[runtime.LabelPool] != "" {
			t.Errorf("%s labels after take = %v", kind, l)
		}
	}
	p := runningPod(ctx, t, c, ns, "agent")
	if p.Labels[runtime.LabelTask] != taskID || p.Labels[runtime.LabelPool] != "" {
		t.Errorf("pod labels after take = %v", p.Labels)
	}
	if out, code := execOut(ctx, t, r, ns, "agent", "sh", "-c", "test ! -e /code/pool.txt && cat /code/index.html"); code != 0 || out != pageBody {
		t.Fatalf("code after take: %q, exit %d", out, code)
	}
	found, err := r.List(ctx, instance)
	if err != nil || len(found) != 1 || found[0].TaskID != taskID || found[0].Pool != "" {
		t.Fatalf("List after take = %+v, %v", found, err)
	}

	// Asleep: the agent goes to zero, the volume stays; awake it comes back
	// with its files.
	if _, code := execOut(ctx, t, r, ns, "agent", "sh", "-c", "echo work > /code/work.txt && echo home > $HOME/home.txt"); code != 0 {
		t.Fatalf("write: exit %d", code)
	}
	take.Asleep = true
	if err := r.Ensure(ctx, take); err != nil {
		t.Fatalf("Ensure asleep: %v", err)
	}
	eventually(ctx, t, "agent scaled to zero", func() (bool, error) {
		pods, err := c.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: runtime.LabelService + "=agent"})
		return err == nil && len(pods.Items) == 0, err
	})
	st, err := r.Status(ctx, ns)
	if err != nil || !st.Exists || st.Ready["agent"] || len(st.Problems) != 0 {
		t.Fatalf("asleep status = %+v, %v", st, err)
	}
	if _, err := c.CoreV1().PersistentVolumeClaims(ns).Get(ctx, claimName, metav1.GetOptions{}); err != nil {
		t.Fatalf("asleep: claim: %v", err)
	}
	take.Asleep = false
	if err := r.Ensure(ctx, take); err != nil {
		t.Fatalf("Ensure awake: %v", err)
	}
	waitReady(ctx, t, r, ns, "agent")
	if out, code := execOut(ctx, t, r, ns, "agent", "sh", "-c", "cat /code/work.txt $HOME/home.txt"); code != 0 || out != "work\nhome\n" {
		t.Fatalf("after waking: %q, exit %d", out, code)
	}
}

// The admission policy (deploy/runner/admission.yaml, applied with
// rbac.yaml and the instance ConfigMap) lets the runner itself make a
// waiting workspace and swap its labels for a task's, and still refuses a
// label change outside its namespaces. Set SHIPLOG_POLICY_INSTANCE to the
// ConfigMap's instance to run it.
func TestClusterPolicyLabelSwap(t *testing.T) {
	instance := os.Getenv("SHIPLOG_POLICY_INSTANCE")
	if instance == "" {
		t.Skip("SHIPLOG_POLICY_INSTANCE is not set: deploy/runner admission.yaml and rbac.yaml are not applied")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	admin := clusterClient(t)
	cfg := clusterConfig(t)
	cfg.Impersonate.UserName = "system:serviceaccount:shiplog-runner:shiplog-runner"
	runner, err := k8s.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(runner, Settings{Instance: instance, RunnerNamespace: "shiplog-runner", CodePort: codePort})
	if err != nil {
		t.Fatal(err)
	}
	ns := runtime.PoolNamespace(instance)
	t.Cleanup(func() { _ = admin.CoreV1().Namespaces().Delete(context.Background(), ns, metav1.DeleteOptions{}) })
	pool := runtime.Spec{
		Instance: instance, Pool: clusterProject, Namespace: ns, CodeURL: "http://code.invalid/code.tar.gz",
		Limits:   runtime.Limits{MemoryMiB: 1024, CPUMilli: 1000, Pods: 20, DiskMiB: 2048},
		Services: []runtime.Service{clusterAgent()},
	}
	if err := r.Ensure(ctx, pool); err != nil {
		t.Fatalf("Ensure pool as the runner: %v", err)
	}
	take := pool
	take.Pool, take.TaskID, take.Asleep = "", "7a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d", true
	if err := r.Ensure(ctx, take); err != nil {
		t.Fatalf("take and sleep as the runner: %v", err)
	}
	if task, p := nsLabels(ctx, t, admin, ns); task != take.TaskID || p != "" {
		t.Fatalf("labels after take: task %q pool %q", task, p)
	}

	victim := "slt-" + randomInstance(t) + "-victim"
	if _, err := admin.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: victim}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.CoreV1().Namespaces().Delete(context.Background(), victim, metav1.DeleteOptions{}) })
	_, err = runner.CoreV1().Namespaces().Patch(ctx, victim, types.MergePatchType,
		[]byte(`{"metadata":{"labels":{"`+runtime.LabelTask+`":"x"}}}`), metav1.PatchOptions{})
	if err == nil || !(apierrors.IsForbidden(err) || apierrors.IsInvalid(err)) || !strings.Contains(err.Error(), "shiplog-runner") {
		t.Fatalf("labelling %s as the runner: err = %v, want the policy's refusal", victim, err)
	}
}
