//go:build cluster

package kubernetes

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

// A NoCode Job (the push Job of milestone 5) runs beside the services
// without restarting them, has its Secret only in its own container, and
// reports its termination message when done and its exit code when not.
// A new CodeVersion refills /code in place.
func TestClusterNoCodeJobAndCodeVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	c := clusterClient(t)
	instance := randomInstance(t)
	runnerNS := "slt-" + instance + "-runner"
	codeURL := startCodeServer(ctx, t, c, runnerNS)

	r, err := New(c, Settings{Instance: instance, RunnerNamespace: runnerNS, CodePort: codePort,
		ToolImage: testToolImageFor(), RESTConfig: clusterConfig(t)})
	if err != nil {
		t.Fatal(err)
	}
	spec := clusterTask(t, instance, codeURL)
	cleanupTask(t, r, spec.Namespace)
	spec.CodeVersion = "v1"
	spec.Services = []runtime.Service{
		{Name: "agent", Image: DefaultHelperImage, Run: "exec sleep 1000000", PersistentHome: true, MemoryMiB: 64},
	}
	if err := r.Ensure(ctx, spec); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	waitReady(ctx, t, r, spec.Namespace, "agent")
	if _, code := execOut(ctx, t, r, spec.Namespace, "agent", "sh", "-c", "echo agent > /code/agent.txt"); code != 0 {
		t.Fatalf("write: exit %d", code)
	}
	before := runningPod(ctx, t, c, spec.Namespace, "agent")

	const token = "ghs_cluster-test-token"
	spec.Jobs = []runtime.Job{
		{Name: "push-1", Image: testToolImageFor(), NoCode: true, MemoryMiB: runtime.NoCodeMemoryMiB, TimeoutSecs: 300,
			SecretEnv: map[string]string{"PUSH_TOKEN": token},
			Run:       `test "$PUSH_TOKEN" = ` + token + `; test "$(pwd)" = /tmp; test ! -e /code/agent.txt; echo "shiplog-pushed a b" > /dev/termination-log`},
		{Name: "push-2", Image: testToolImageFor(), NoCode: true, MemoryMiB: runtime.NoCodeMemoryMiB, TimeoutSecs: 300,
			Run: `echo ".github/workflows/ci.yml" >&2; exit 12`},
	}
	if err := r.Ensure(ctx, spec); err == nil {
		t.Fatal("two NoCode Jobs beyond the headroom were taken")
	}
	spec.Jobs = spec.Jobs[:1]
	if err := r.Ensure(ctx, spec); err != nil {
		t.Fatalf("Ensure with the Job: %v", err)
	}
	if st := waitJob(ctx, t, r, spec.Namespace, "push-1"); !st.Done || st.Message != "shiplog-pushed a b" {
		t.Fatalf("push-1: %+v", st)
	}
	if out, _ := execOut(ctx, t, r, spec.Namespace, "agent", "sh", "-c", "env; cat /var/run/secrets/kubernetes.io/serviceaccount/token 2>/dev/null"); strings.Contains(out, token) {
		t.Fatal("the agent container sees the push token")
	}
	if p := runningPod(ctx, t, c, spec.Namespace, "agent"); p.Name != before.Name {
		t.Fatal("adding a NoCode Job restarted the agent")
	}

	spec.Jobs = []runtime.Job{{Name: "push-2", Image: testToolImageFor(), NoCode: true, MemoryMiB: runtime.NoCodeMemoryMiB, TimeoutSecs: 300,
		Run: `echo ".github/workflows/ci.yml" > /dev/termination-log; exit 12`}}
	if err := r.Ensure(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if st := waitJob(ctx, t, r, spec.Namespace, "push-2"); !st.Failed || st.ExitCode != 12 || !strings.Contains(st.Message, ".github/workflows/ci.yml") {
		t.Fatalf("push-2: %+v", st)
	}

	// A new code version: the volume is emptied and refilled.
	spec.Jobs, spec.CodeVersion = nil, "v2"
	if err := r.Ensure(ctx, spec); err != nil {
		t.Fatal(err)
	}
	eventually(ctx, t, "agent replaced", func() (bool, error) {
		return runningPod(ctx, t, c, spec.Namespace, "agent").Name != before.Name, nil
	})
	waitReady(ctx, t, r, spec.Namespace, "agent")
	if out, code := execOut(ctx, t, r, spec.Namespace, "agent", "sh", "-c", "test ! -e /code/agent.txt && cat /code/index.html"); code != 0 || out != pageBody {
		t.Fatalf("after the new version: %q, exit %d", out, code)
	}
}
