package kubernetes

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const (
	testToolImage = "ghcr.io/x/shiplog-toolchain:main"
	preparedURL   = "http://shiplog-runner.shiplog-runner.svc:8081/prepared/" + testTask + "/key"
	uploadURL     = "http://shiplog-runner.shiplog-runner.svc:8081/prepared/" + testTask + "/upload"
)

func okJob(name string) runtime.Job {
	return runtime.Job{Name: name, Image: "golang:1.26", Run: "go mod download", MemoryMiB: 256, TimeoutSecs: 600}
}

func jobsTest(t *testing.T, objs ...k8sruntime.Object) (*Runtime, *fake.Clientset) {
	t.Helper()
	return newTestWith(t, Settings{Instance: testInstance, RunnerNamespace: "shiplog-runner", CodePort: 8081,
		ToolImage: testToolImage, DataNamespace: "shiplog-data"}, objs...)
}

// jobSpec has a NoCode service, a prepared archive, a Job with secrets and a
// Job that uploads.
func jobSpec() runtime.Spec {
	s := twoServices()
	s.PreparedURL = preparedURL
	s.Services[1] = runtime.Service{Name: "redis", Image: "redis:7-alpine", Run: "redis-server", Port: 6379, ReadySecs: 30, MemoryMiB: 128, NoCode: true}
	migrate := okJob("pgtpl-0123456789ab")
	migrate.Env = map[string]string{"PGHOST": "postgres.shiplog-data.svc"}
	migrate.SecretEnv = map[string]string{"PGPASSWORD": "s3cret", "DATABASE_URL": "postgres://u:s3cret@h/db"}
	prepare := okJob("prepare-0123456789ab")
	prepare.UploadURL = uploadURL
	prepare.SecretEnv = map[string]string{"KIT_READ_TOKEN": "tok"}
	s.Jobs = []runtime.Job{migrate, prepare}
	return s
}

func TestEnsureJobObjects(t *testing.T) {
	r, c := jobsTest(t)
	ctx := context.Background()
	s := jobSpec()
	creates := 0
	c.PrependReactor("create", "jobs", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		creates++
		return false, nil, nil
	})
	for range 2 { // existing Jobs are left alone, never changed
		if err := r.Ensure(ctx, s); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
	}
	if creates != 2 {
		t.Errorf("%d job creates, want 2", creates)
	}

	np, err := c.NetworkingV1().NetworkPolicies(s.Namespace).Get(ctx, "default", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(np.Spec.Egress) != 5 {
		t.Fatalf("egress has %d rules", len(np.Spec.Egress))
	}
	data := np.Spec.Egress[4]
	if len(data.To) != 1 || data.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "shiplog-data" ||
		data.To[0].PodSelector.MatchLabels["app.kubernetes.io/part-of"] != "shiplog-data" || data.To[0].IPBlock != nil ||
		len(data.Ports) != 2 || data.Ports[0].Port.IntVal != 5432 || data.Ports[1].Port.IntVal != 9000 ||
		*data.Ports[0].Protocol != corev1.ProtocolTCP || *data.Ports[1].Protocol != corev1.ProtocolTCP {
		t.Errorf("data egress = %+v", data)
	}

	// A service with code fills the code volume, prepared archive first.
	web, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, "web", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkDeployment(t, web, s.Services[0])
	if got := envOf(web.Spec.Template.Spec.InitContainers[1])["PREPARED_URL"]; got != preparedURL {
		t.Errorf("web: PREPARED_URL = %q", got)
	}

	// NoCode: no code container or volume, runs in /.
	rd, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, "redis", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p := rd.Spec.Template.Spec
	if len(p.InitContainers) != 1 || p.InitContainers[0].Name != "wait-for-rules" {
		t.Errorf("redis init containers = %+v", p.InitContainers)
	}
	vols := []string{}
	for _, v := range p.Volumes {
		vols = append(vols, v.Name)
	}
	if !slices.Equal(vols, []string{"home", "tmp"}) {
		t.Errorf("redis volumes = %v", vols)
	}
	app := p.Containers[0]
	if app.WorkingDir != "/" || !slices.Equal(app.Command, []string{"sh", "-c", "redis-server"}) || envOf(app)["HOME"] != "/home/sl" {
		t.Errorf("redis app = %+v", app)
	}
	for _, m := range app.VolumeMounts {
		if m.Name == "code" {
			t.Error("redis mounts code")
		}
	}

	// The Job without upload: Run is the main container and has the Secret.
	migrate := getJob(t, c, s, "pgtpl-0123456789ab")
	checkJob(t, migrate, s.Jobs[0])
	mp := migrate.Spec.Template.Spec
	if len(mp.InitContainers) != 2 || mp.InitContainers[1].Name != "code" || len(mp.Containers) != 1 {
		t.Fatalf("migrate containers = %+v / %+v", mp.InitContainers, mp.Containers)
	}
	checkPrepared(t, "migrate", mp.InitContainers[1], true)
	run := mp.Containers[0]
	if run.Name != "run" || run.Image != "golang:1.26" || !slices.Equal(run.Command, []string{"sh", "-ec", "go mod download"}) ||
		run.WorkingDir != "/code" || envOf(run)["PGHOST"] != "postgres.shiplog-data.svc" || envOf(run)["HOME"] != "/home/sl" {
		t.Errorf("migrate run = %+v", run)
	}
	if got := secretRefs(run); !slices.Equal(got, []string{"DATABASE_URL", "PGPASSWORD"}) {
		t.Errorf("migrate secret refs = %v", got)
	}
	for _, ic := range mp.InitContainers {
		if len(secretRefs(ic)) > 0 {
			t.Errorf("init %s has secrets", ic.Name)
		}
	}
	sec, err := c.CoreV1().Secrets(s.Namespace).Get(ctx, "pgtpl-0123456789ab", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sec.Labels[labelJob] != "pgtpl-0123456789ab" || sec.Labels[runtime.LabelTask] != testTask ||
		sec.StringData["PGPASSWORD"] != "s3cret" || len(sec.StringData) != 2 {
		t.Errorf("secret = %+v", sec)
	}

	// The Job with upload: Run is an init container; the upload runs in the
	// tool image, without the prepared archive and without secrets.
	prep := getJob(t, c, s, "prepare-0123456789ab")
	checkJob(t, prep, s.Jobs[1])
	pp := prep.Spec.Template.Spec
	if len(pp.InitContainers) != 3 || pp.InitContainers[1].Name != "code" || pp.InitContainers[2].Name != "run" || len(pp.Containers) != 1 {
		t.Fatalf("prepare containers = %+v / %+v", pp.InitContainers, pp.Containers)
	}
	checkPrepared(t, "prepare", pp.InitContainers[1], false)
	if got := secretRefs(pp.InitContainers[2]); !slices.Equal(got, []string{"KIT_READ_TOKEN"}) {
		t.Errorf("prepare run secret refs = %v", got)
	}
	up := pp.Containers[0]
	e := envOf(up)
	if up.Name != "upload" || up.Image != testToolImage || len(secretRefs(up)) != 0 || e["UPLOAD_URL"] != uploadURL ||
		e["CODE_URL"] != s.CodeURL || !strings.Contains(up.Command[2], "curl -fsS -X POST -T - -H 'Content-Type: application/gzip'") {
		t.Errorf("upload container = %+v", up)
	}
	mounts := map[string]string{}
	for _, m := range up.VolumeMounts {
		mounts[m.MountPath] = m.Name
	}
	if mounts["/pack/code"] != "code" || mounts["/pack/home"] != "home" || mounts["/tmp"] != "tmp" || len(mounts) != 3 {
		t.Errorf("upload mounts = %v", mounts)
	}
}

func getJob(t *testing.T, c *fake.Clientset, s runtime.Spec, name string) *batchv1.Job {
	t.Helper()
	j, err := c.BatchV1().Jobs(s.Namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func checkJob(t *testing.T, j *batchv1.Job, want runtime.Job) {
	t.Helper()
	for k, v := range map[string]string{runtime.LabelManagedBy: runtime.ManagedBy, runtime.LabelInstance: testInstance,
		runtime.LabelTask: testTask, labelJob: want.Name} {
		if j.Labels[k] != v || j.Spec.Template.Labels[k] != v {
			t.Errorf("%s: label %s = %q / %q", want.Name, k, j.Labels[k], j.Spec.Template.Labels[k])
		}
	}
	if _, ok := j.Spec.Template.Labels[runtime.LabelService]; ok {
		t.Errorf("%s: pod has a service label", want.Name)
	}
	if j.Spec.BackoffLimit == nil || *j.Spec.BackoffLimit != 0 || j.Spec.ActiveDeadlineSeconds == nil ||
		*j.Spec.ActiveDeadlineSeconds != int64(want.TimeoutSecs) || j.Spec.TTLSecondsAfterFinished != nil {
		t.Errorf("%s: job spec = %+v", want.Name, j.Spec)
	}
	p := j.Spec.Template.Spec
	if p.RestartPolicy != corev1.RestartPolicyNever || p.AutomountServiceAccountToken == nil || *p.AutomountServiceAccountToken ||
		p.SecurityContext == nil || p.SecurityContext.RunAsNonRoot == nil || !*p.SecurityContext.RunAsNonRoot ||
		p.SecurityContext.SeccompProfile == nil || p.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("%s: pod = %+v", want.Name, p)
	}
	if p.InitContainers[0].Name != "wait-for-rules" {
		t.Errorf("%s: first init container %s", want.Name, p.InitContainers[0].Name)
	}
	for _, c := range append(slices.Clone(p.InitContainers), p.Containers...) {
		cs := c.SecurityContext
		if c.TerminationMessagePolicy != corev1.TerminationMessageFallbackToLogsOnError || cs == nil ||
			cs.AllowPrivilegeEscalation == nil || *cs.AllowPrivilegeEscalation || !slices.Equal(cs.Capabilities.Drop, []corev1.Capability{"ALL"}) {
			t.Errorf("%s/%s: container = %+v", want.Name, c.Name, c)
		}
		if _, ok := c.Resources.Limits[corev1.ResourceMemory]; !ok {
			t.Errorf("%s/%s: no memory limit", want.Name, c.Name)
		}
	}
	main := p.Containers[0]
	if got := main.Resources.Limits.Memory(); got.Cmp(mib(want.MemoryMiB)) != 0 {
		t.Errorf("%s: memory %s", want.Name, got)
	}
}

// checkPrepared checks the code init container fetches the prepared archive
// into the code and home volumes (or does not).
func checkPrepared(t *testing.T, who string, code corev1.Container, want bool) {
	t.Helper()
	mounts := map[string]string{}
	for _, m := range code.VolumeMounts {
		mounts[m.MountPath] = m.Name
	}
	got := envOf(code)["PREPARED_URL"]
	if want && (got != preparedURL || mounts["/pack/code"] != "code" || mounts["/pack/home"] != "home" || mounts["/code"] != "code") {
		t.Errorf("%s: code container without the prepared archive: %+v", who, code)
	}
	if !want && (got != "" || len(mounts) != 1) {
		t.Errorf("%s: code container fetches the prepared archive: %+v", who, code)
	}
}

func secretRefs(c corev1.Container) []string {
	var out []string
	for _, e := range c.Env {
		if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
			out = append(out, e.Name)
		}
	}
	slices.Sort(out)
	return out
}

func TestEnsurePrunesJobs(t *testing.T) {
	r, c := newTestWith(t, Settings{Instance: testInstance, RunnerNamespace: "shiplog-runner", CodePort: 8081, ToolImage: testToolImage})
	ctx := context.Background()
	s := jobSpec()
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	var policies []metav1.DeletionPropagation
	c.PrependReactor("delete", "jobs", func(a k8stesting.Action) (bool, k8sruntime.Object, error) {
		if o := a.(k8stesting.DeleteActionImpl).DeleteOptions.PropagationPolicy; o != nil {
			policies = append(policies, *o)
		}
		return false, nil, nil
	})
	// The runner drops a finished Job; services may be empty too.
	s.Jobs = s.Jobs[1:]
	s.Services = nil
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := c.BatchV1().Jobs(s.Namespace).Get(ctx, "pgtpl-0123456789ab", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("dropped job kept: %v", err)
	}
	if _, err := c.CoreV1().Secrets(s.Namespace).Get(ctx, "pgtpl-0123456789ab", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("dropped job's secret kept: %v", err)
	}
	if !slices.Equal(policies, []metav1.DeletionPropagation{metav1.DeletePropagationBackground}) {
		t.Errorf("propagation = %v", policies)
	}
	if _, err := c.BatchV1().Jobs(s.Namespace).Get(ctx, "prepare-0123456789ab", metav1.GetOptions{}); err != nil {
		t.Errorf("kept job gone: %v", err)
	}
	if _, err := c.CoreV1().Secrets(s.Namespace).Get(ctx, "prepare-0123456789ab", metav1.GetOptions{}); err != nil {
		t.Errorf("kept job's secret gone: %v", err)
	}
	deps, err := c.AppsV1().Deployments(s.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || len(deps.Items) != 0 {
		t.Errorf("deployments left with no services: %d, %v", len(deps.Items), err)
	}
}

// A Secret left by a try whose Job was not created is replaced, never read.
func TestEnsureReplacesLeftSecret(t *testing.T) {
	ns := runtime.Namespace(testInstance, testTask)
	old := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "pgtpl-0123456789ab", Namespace: ns},
		StringData: map[string]string{"PGPASSWORD": "old"}}
	r, c := newTestWith(t, Settings{Instance: testInstance, RunnerNamespace: "shiplog-runner", CodePort: 8081, ToolImage: testToolImage}, old)
	ctx := context.Background()
	if err := r.Ensure(ctx, jobSpec()); err != nil {
		t.Fatal(err)
	}
	for _, a := range c.Actions() {
		if a.GetResource().Resource == "secrets" && (a.GetVerb() == "get" || a.GetVerb() == "list" || a.GetVerb() == "patch") {
			t.Errorf("runtime used %s on secrets, which rbac.yaml does not allow", a.GetVerb())
		}
	}
	sec, err := c.CoreV1().Secrets(ns).Get(ctx, "pgtpl-0123456789ab", metav1.GetOptions{})
	if err != nil || sec.StringData["PGPASSWORD"] != "s3cret" {
		t.Errorf("secret = %+v, %v", sec, err)
	}
}

func testJob(name string, conds ...batchv1.JobCondition) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: runtime.Namespace(testInstance, testTask),
			Labels: map[string]string{runtime.LabelManagedBy: runtime.ManagedBy, labelJob: name}},
		Status: batchv1.JobStatus{Conditions: conds},
	}
}

func jobPod(name, job string, init, main []corev1.ContainerStatus) *corev1.Pod {
	p := pod(name, "", corev1.PodStatus{InitContainerStatuses: init, ContainerStatuses: main})
	delete(p.Labels, runtime.LabelService)
	p.Labels[labelJob] = job
	return p
}

func TestStatusJobs(t *testing.T) {
	ctx := context.Background()
	ns := runtime.Namespace(testInstance, testTask)
	failed := batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded", Message: "Job has reached the specified backoff limit"}
	exit := func(name string, code int32, msg string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, Message: msg}}}
	}
	long := strings.Repeat("x", 3000) + "é" + "last line"
	r, _ := jobsTest(t,
		managedNS(ns, testInstance, testTask),
		testJob("done", batchv1.JobCondition{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}),
		testJob("running"),
		testJob("broken", failed),
		testJob("noisy", failed),
		testJob("late", batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "DeadlineExceeded", Message: "Job was active longer than specified deadline"}),
		testJob("pending"),
		jobPod("broken-1", "broken", []corev1.ContainerStatus{exit("wait-for-rules", 0, ""), exit("run", 2, "npm ERR! missing script\n")}, nil),
		jobPod("noisy-1", "noisy", nil, []corev1.ContainerStatus{exit("run", 1, long)}),
		jobPod("pending-1", "pending", nil, []corev1.ContainerStatus{{Name: "run", Image: "nope:1",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}}),
	)
	st, err := r.Status(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Jobs) != 6 || !st.Jobs["done"].Done || st.Jobs["done"].Failed || st.Jobs["running"] != (runtime.JobStatus{}) {
		t.Errorf("jobs = %+v", st.Jobs)
	}
	if b := st.Jobs["broken"]; !b.Failed || b.Done || b.Message != "npm ERR! missing script" {
		t.Errorf("broken = %+v", b)
	}
	if n := st.Jobs["noisy"]; len(n.Message) > 2000 || !strings.HasSuffix(n.Message, "last line") || !strings.HasPrefix(n.Message, "x") {
		t.Errorf("noisy message: %d bytes, %q...", len(n.Message), n.Message[:20])
	}
	if l := st.Jobs["late"]; !l.Failed || l.Message != "DeadlineExceeded: Job was active longer than specified deadline" {
		t.Errorf("late = %+v", l)
	}
	// A Job's exit is its JobStatus, never a problem that fails the task.
	if len(st.Problems) != 0 {
		t.Errorf("problems = %v", st.Problems)
	}
	if !slices.Equal(st.Waiting, []string{"job pending: ImagePullBackOff: nope:1"}) {
		t.Errorf("waiting = %v", st.Waiting)
	}
}

func TestTail(t *testing.T) {
	if got := tail("abc", 5); got != "abc" {
		t.Errorf("short = %q", got)
	}
	// "é" is two bytes; a cut through it drops the broken half.
	if got := tail("aé"+"bc", 3); got != "bc" {
		t.Errorf("cut = %q", got)
	}
}

// A NoCode Job (the push Job, milestone 5) runs without code in /tmp, in
// the quota's headroom: adding it changes no service's pod.
func TestEnsureNoCodeJob(t *testing.T) {
	r, c := jobsTest(t)
	ctx := context.Background()
	s := twoServices()
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	before, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, "web", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	push := runtime.Job{Name: "push-7", Image: testToolImage, Run: "git --version", NoCode: true, MemoryMiB: runtime.NoCodeMemoryMiB, TimeoutSecs: 600,
		Env: map[string]string{"BRANCH": "task/1-x"}, SecretEnv: map[string]string{"PUSH_TOKEN": "ghs_secret"}}
	s.Jobs = []runtime.Job{push}
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	after, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, "web", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.Spec.Template, after.Spec.Template) {
		t.Error("adding a NoCode Job changed the services' pods")
	}
	j := getJob(t, c, s, "push-7")
	checkJob(t, j, push)
	p := j.Spec.Template.Spec
	if len(p.InitContainers) != 1 || p.InitContainers[0].Name != "wait-for-rules" || len(p.Containers) != 1 {
		t.Fatalf("push containers = %+v / %+v", p.InitContainers, p.Containers)
	}
	vols := []string{}
	for _, v := range p.Volumes {
		vols = append(vols, v.Name)
	}
	if !slices.Equal(vols, []string{"home", "tmp"}) {
		t.Errorf("push volumes = %v", vols)
	}
	run := p.Containers[0]
	if run.WorkingDir != "/tmp" || envOf(run)["BRANCH"] != "task/1-x" || envOf(run)["PUSH_TOKEN"] != "" {
		t.Errorf("push run = %+v", run)
	}
	if got := secretRefs(run); !slices.Equal(got, []string{"PUSH_TOKEN"}) {
		t.Errorf("push secret refs = %v", got)
	}
	for _, m := range run.VolumeMounts {
		if m.Name == "code" {
			t.Error("push Job mounts code")
		}
	}
	if cpu := run.Resources.Limits.Cpu(); cpu.MilliValue() != 500 {
		t.Errorf("push cpu = %s", cpu)
	}

	// More than the headroom, or an upload without code, is refused.
	big := push
	big.MemoryMiB = runtime.NoCodeMemoryMiB + 1
	s.Jobs = []runtime.Job{big}
	if err := r.Ensure(ctx, s); err == nil || !strings.Contains(err.Error(), "without code") {
		t.Errorf("too big: %v", err)
	}
	up := push
	up.UploadURL = uploadURL
	s.Jobs = []runtime.Job{up}
	if err := r.Ensure(ctx, s); err == nil || !strings.Contains(err.Error(), "needs the code") {
		t.Errorf("upload without code: %v", err)
	}
}

// A done Job carries its termination message; a failed one its exit code.
func TestStatusJobEnds(t *testing.T) {
	ns := runtime.Namespace(testInstance, testTask)
	end := func(name string, code int32, msg string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, Message: msg}}}
	}
	failed := batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}
	r, _ := jobsTest(t,
		managedNS(ns, testInstance, testTask),
		testJob("push-1", batchv1.JobCondition{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}),
		testJob("push-2", failed),
		jobPod("push-1-a", "push-1", []corev1.ContainerStatus{end("wait-for-rules", 0, "")}, []corev1.ContainerStatus{end("run", 0, "shiplog-pushed a b\n")}),
		jobPod("push-2-a", "push-2", []corev1.ContainerStatus{end("wait-for-rules", 0, "")}, []corev1.ContainerStatus{end("run", 10, "rejected\n")}),
	)
	st, err := r.Status(context.Background(), ns)
	if err != nil {
		t.Fatal(err)
	}
	if d := st.Jobs["push-1"]; !d.Done || d.Message != "shiplog-pushed a b" || d.ExitCode != 0 {
		t.Errorf("done = %+v", d)
	}
	if f := st.Jobs["push-2"]; !f.Failed || f.Message != "rejected" || f.ExitCode != 10 {
		t.Errorf("failed = %+v", f)
	}
}

// A PR preview's code version reaches the code container; a new one
// changes the pod, so the services restart and refill the volume.
func TestEnsureCodeVersion(t *testing.T) {
	r, c := jobsTest(t)
	ctx := context.Background()
	s := twoServices()
	version := func() string {
		d, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, "web", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return envOf(d.Spec.Template.Spec.InitContainers[1])["CODE_VERSION"]
	}
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	if v := version(); v != "" {
		t.Errorf("version without one = %q", v)
	}
	s.CodeVersion = "0123456789abcdef0123456789abcdef01234567"
	if err := r.Ensure(ctx, s); err != nil {
		t.Fatal(err)
	}
	if v := version(); v != s.CodeVersion {
		t.Errorf("version = %q", v)
	}
	s.CodeVersion = "a b"
	if err := r.Ensure(ctx, s); err == nil {
		t.Error("a code version with a space was taken")
	}
}

// A data container's data lives in its pod, so its pod must not change when
// a Job or more services join it: Recreate would restart it empty.
func TestDataContainerSurvivesNewPods(t *testing.T) {
	r, c := jobsTest(t)
	ctx := context.Background()
	full := jobSpec()
	template := func(s runtime.Spec) corev1.PodTemplateSpec {
		t.Helper()
		if err := r.Ensure(ctx, s); err != nil {
			t.Fatal(err)
		}
		d, err := c.AppsV1().Deployments(s.Namespace).Get(ctx, "redis", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return d.Spec.Template
	}
	alone, withJobs, withServices := full, full, full
	alone.Services, alone.Jobs = full.Services[1:], nil
	withJobs.Services = full.Services[1:]
	withServices.Jobs = nil
	want := template(alone)
	for name, s := range map[string]runtime.Spec{"jobs": withJobs, "services": withServices, "both": full} {
		if !reflect.DeepEqual(want, template(s)) {
			t.Errorf("adding %s changed the data container's pod", name)
		}
	}
}

// The parts of the pods add up to at most the task's limits.
func TestSharesFitLimits(t *testing.T) {
	lim := runtime.Limits{CPUMilli: 4000, DiskMiB: 10240}
	data := runtime.Service{NoCode: true}
	s := runtime.Spec{Services: []runtime.Service{{}, {}, {}, data, data, data}, Jobs: []runtime.Job{{}, {NoCode: true}}}
	code, d := shares(lim, s)
	if cpu, disk := 4*code.CPUMilli+3*d.CPUMilli, 4*code.DiskMiB+3*d.DiskMiB; cpu > lim.CPUMilli || disk > ephemeralMiB(lim) || code.CPUMilli < 400 {
		t.Errorf("shares = %+v, %+v: %d millicores, %d MiB", code, d, cpu, disk)
	}
}
