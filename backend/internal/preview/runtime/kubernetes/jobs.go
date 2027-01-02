package kubernetes

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	batchv1ac "k8s.io/client-go/applyconfigurations/batch/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

// maxJobMessage bounds JobStatus.Message (the tail is kept).
const maxJobMessage = 2000

func jobLabels(instance, task, job string) map[string]string {
	l := labelsFor(instance, task)
	l[labelJob] = job
	return l
}

// jobSecret holds a Job's SecretEnv, one key per variable.
func jobSecret(ns string, labels map[string]string, j runtime.Job) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: j.Name, Namespace: ns, Labels: labels},
		Type:       corev1.SecretTypeOpaque,
		StringData: maps.Clone(j.SecretEnv),
	}
}

// jobAC is a Job's object. The container that runs Run (the main one, or
// with an UploadURL the init container "run") alone gets the Secret; the
// upload container runs in the tool image with only the two URLs. A NoCode
// Job's pod (parts without code) has no code volume and starts in /tmp.
func jobAC(ns string, labels map[string]string, j runtime.Job, parts podParts, toolImage string) *batchv1ac.JobApplyConfiguration {
	envs := homeEnv(j.Env)
	for _, k := range slices.Sorted(maps.Keys(j.SecretEnv)) {
		envs = append(envs, corev1ac.EnvVar().WithName(k).WithValueFrom(corev1ac.EnvVarSource().
			WithSecretKeyRef(corev1ac.SecretKeySelector().WithName(j.Name).WithKey(k))))
	}
	dir := codeDir
	if j.NoCode {
		dir = tmpDir
	}
	run := hardenedContainer(corev1ac.Container().
		WithName("run").
		WithImage(j.Image).
		WithCommand("sh", "-ec", j.Run).
		WithWorkingDir(dir).
		WithEnv(envs...).
		WithVolumeMounts(workMounts(!j.NoCode)...).
		WithResources(parts.mainResources()))

	pod := parts.podSpec().WithRestartPolicy(corev1.RestartPolicyNever)
	if j.UploadURL == "" {
		pod.WithContainers(run)
	} else {
		upload := hardenedContainer(corev1ac.Container().
			WithName("upload").
			WithImage(toolImage).
			WithCommand("sh", "-c", uploadScript).
			WithWorkingDir(tmpDir).
			WithEnv(env("HOME", homeDir, "CODE_URL", parts.spec.CodeURL, "UPLOAD_URL", j.UploadURL)...).
			WithVolumeMounts(mount("code", packDir+"/code"), mount("home", packDir+"/home"), mount("tmp", tmpDir)).
			WithResources(parts.mainResources()))
		pod.WithInitContainers(run).WithContainers(upload)
	}

	return batchv1ac.Job(j.Name, ns).WithLabels(labels).
		WithSpec(batchv1ac.JobSpec().
			WithBackoffLimit(0).
			WithActiveDeadlineSeconds(int64(j.TimeoutSecs)).
			WithTemplate(corev1ac.PodTemplateSpec().WithLabels(labels).WithSpec(pod)))
}

// ensureJobs creates the Spec's Jobs that do not exist yet (Jobs are
// immutable: create, never apply) and deletes this task's Jobs, and their
// Secrets, that are no longer in the Spec.
func (r *Runtime) ensureJobs(ctx context.Context, s runtime.Spec, parts func(runtime.Job) podParts) error {
	jobs := r.c.BatchV1().Jobs(s.Namespace)
	// ponytail: unpaged list; a task has a handful of Jobs at a time.
	have, err := jobs.List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(labelsFor(s.Instance, s.TaskID)).String()})
	if err != nil {
		return fmt.Errorf("list jobs: %w", err)
	}
	exists := map[string]bool{}
	for _, j := range have.Items {
		exists[j.Name] = true
	}
	want := map[string]bool{}
	for _, j := range s.Jobs {
		want[j.Name] = true
		if exists[j.Name] {
			continue
		}
		l := jobLabels(s.Instance, s.TaskID, j.Name)
		if len(j.SecretEnv) > 0 {
			if err := r.createSecret(ctx, jobSecret(s.Namespace, l, j)); err != nil {
				return fmt.Errorf("job %s: %w", j.Name, err)
			}
		}
		obj, err := fromAC[batchv1.Job](jobAC(s.Namespace, l, j, parts(j), r.set.ToolImage))
		if err != nil {
			return fmt.Errorf("job %s: %w", j.Name, err)
		}
		if _, err := jobs.Create(ctx, obj, metav1.CreateOptions{FieldManager: fieldManager}); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create job %s: %w", j.Name, err)
		}
	}
	bg := metav1.DeletePropagationBackground
	for _, j := range have.Items {
		if want[j.Name] {
			continue
		}
		if err := jobs.Delete(ctx, j.Name, metav1.DeleteOptions{PropagationPolicy: &bg}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete old job %s: %w", j.Name, err)
		}
		// ponytail: the runner may not list Secrets (rbac.yaml), so only a
		// dropped Job's Secret is deleted; one whose Job create failed and
		// was never retried stays until the namespace goes.
		if err := r.c.CoreV1().Secrets(s.Namespace).Delete(ctx, j.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete secret of old job %s: %w", j.Name, err)
		}
	}
	return nil
}

// createSecret creates sec, replacing one left by an earlier try whose Job
// was not created: the runner may create and delete Secrets, never read or
// patch them.
func (r *Runtime) createSecret(ctx context.Context, sec *corev1.Secret) error {
	secrets := r.c.CoreV1().Secrets(sec.Namespace)
	_, err := secrets.Create(ctx, sec, metav1.CreateOptions{FieldManager: fieldManager})
	if apierrors.IsAlreadyExists(err) {
		if err := secrets.Delete(ctx, sec.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("replace secret: %w", err)
		}
		_, err = secrets.Create(ctx, sec, metav1.CreateOptions{FieldManager: fieldManager})
	}
	if err != nil {
		return fmt.Errorf("create secret: %w", err)
	}
	return nil
}

// jobStatuses reports each of the namespace's Jobs; messages come from its
// pods' failed containers (see jobMessages).
func (r *Runtime) jobStatuses(ctx context.Context, namespace string, opts metav1.ListOptions, pods []corev1.Pod) (map[string]runtime.JobStatus, error) {
	out := map[string]runtime.JobStatus{}
	// ponytail: unpaged list, a task has a handful of Jobs at a time.
	jobs, err := r.c.BatchV1().Jobs(namespace).List(ctx, opts)
	if err != nil {
		return out, fmt.Errorf("list jobs: %w", err)
	}
	ends := jobEnds(pods)
	for _, j := range jobs.Items {
		name := j.Labels[labelJob]
		if name == "" {
			continue
		}
		var st runtime.JobStatus
		for _, c := range j.Status.Conditions {
			if c.Status != corev1.ConditionTrue {
				continue
			}
			switch c.Type {
			case batchv1.JobComplete:
				st.Done = true
				st.Message = strings.TrimSpace(ends[name].done)
			case batchv1.JobFailed:
				st.Failed = true
				st.Message, st.ExitCode = ends[name].failed, ends[name].exit
				if st.Message == "" {
					st.Message = strings.TrimSpace(c.Reason + ": " + c.Message)
				}
			}
		}
		st.Message = tail(st.Message, maxJobMessage)
		out[name] = st
	}
	return out, nil
}

// jobEnd is how a Job's pods ended: the message and exit code of a
// container that failed (init containers first, as they run first), and
// the termination message of its last container that succeeded.
type jobEnd struct {
	failed string
	exit   int
	done   string
}

func jobEnds(pods []corev1.Pod) map[string]jobEnd {
	out := map[string]jobEnd{}
	for _, p := range pods {
		name := p.Labels[labelJob]
		if name == "" {
			continue
		}
		e := out[name]
		for _, c := range append(slices.Clone(p.Status.InitContainerStatuses), p.Status.ContainerStatuses...) {
			t := c.State.Terminated
			switch {
			case t == nil:
			case t.ExitCode == 0:
				e.done = t.Message
			case e.failed == "":
				msg := strings.TrimSpace(t.Message)
				if msg == "" || t.Reason == "OOMKilled" {
					msg = c.Name + ": " + terminated(t)
				}
				e.failed, e.exit = msg, int(t.ExitCode)
			}
		}
		out[name] = e
	}
	return out
}

// tail keeps the last n bytes of s, cut at a character boundary.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[len(s)-n:], "")
}
