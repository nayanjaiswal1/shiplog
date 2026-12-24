package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

// claimName is the task's code volume (milestone 2): one PVC per task
// namespace that every service pod with code mounts, so the services and
// the agent share files and the agent's edits survive pod restarts.
const claimName = "code"

// volDir is where the volume init container mounts the whole claim.
const volDir = "/vol"

// claimMiB is the code volume's size: half the task's disk. The emptyDirs
// (Jobs' code, home, tmp) share the other half, ephemeralMiB.
func claimMiB(lim runtime.Limits) int     { return lim.DiskMiB / 2 }
func ephemeralMiB(lim runtime.Limits) int { return lim.DiskMiB - claimMiB(lim) }

// volumeScript fills the code volume once per task (contracts.md M2 §7) and
// replaces codeScript in service pods: the first pod takes the lock and
// unpacks the prepared archive's code/ and then the code; the others wait
// for .code-ready. With a CODE_VERSION (a PR preview, milestone 5)
// .code-ready holds it, and a volume holding another version is emptied
// and filled again the same way. Each pod then fills its home (on the volume for a
// PersistentHome service, else the home emptyDir under /pack) from the
// prepared archive's home/ once. ponytail: a pod killed while holding the
// lock leaves it; delete the task to recover. Upgrade: lock with a timestamp.
const volumeScript = `set -eu
prep() { # unpack the 1b prepared archive (top folders code/ and home/) into $1
  rm -rf "$1" && mkdir -p "$1" && wget -q -O - "$PREPARED_URL" | tar xzf - -C "$1"
}
ready() {
  [ -f /vol/.code-ready ] && { [ -z "${CODE_VERSION:-}" ] || [ "$(cat /vol/.code-ready)" = "$CODE_VERSION" ]; }
}
mkdir -p /vol/home
if ! ready; then
  if mkdir /vol/.code-lock 2>/dev/null; then
    rm -f /vol/.code-ready
    rm -rf /vol/code && mkdir /vol/code
    if [ -n "${PREPARED_URL:-}" ]; then
      prep /vol/.prep-code
      if [ -d /vol/.prep-code/code ]; then cp -a /vol/.prep-code/code/. /vol/code/; fi
      rm -rf /vol/.prep-code
    fi
    wget -q -O - "$CODE_URL" | tar xzf - --strip-components=1 -C /vol/code
    printf '%s' "${CODE_VERSION:-}" > /vol/.code-ready && rmdir /vol/.code-lock
  else
    i=0; while ! ready; do i=$((i+1)); if [ $i -gt 600 ]; then echo "code: another pod holds the lock for 10 minutes" >&2; exit 1; fi; sleep 1; done
  fi
fi
if [ "${PERSISTENT_HOME:-}" = 1 ]; then h="/vol/home/$SERVICE"; else h=/pack/home; fi
mkdir -p "$h"
if [ -n "${PREPARED_URL:-}" ] && [ ! -f "$h/.shiplog-home-ready" ]; then
  prep "/vol/.prep-$HOSTNAME"
  if [ -d "/vol/.prep-$HOSTNAME/home" ]; then cp -a "/vol/.prep-$HOSTNAME/home/." "$h/"; fi
  rm -rf "/vol/.prep-$HOSTNAME"
fi
touch "$h/.shiplog-home-ready"
`

// codeClaim is the task's code volume.
func codeClaim(ns string, labels map[string]string, lim runtime.Limits, class string) *corev1.PersistentVolumeClaim {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: claimName, Namespace: ns, Labels: labels},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: mib(claimMiB(lim))},
			},
		},
	}
	if class != "" {
		pvc.Spec.StorageClassName = &class
	}
	return pvc
}

// ensureClaim creates the code volume once. A PVC's class and size are
// fixed once bound, so a later Spec with other limits keeps the first one
// (the quota still bounds it). An existing one only gets its labels set
// (a task taking a waiting workspace): the runner may patch a PVC's
// labels, and the admission policy refuses any change to its spec.
// It looks before creating: with the quota's one claim in use, a second
// create is refused as over quota before the API server says it exists.
func (r *Runtime) ensureClaim(ctx context.Context, ns string, labels map[string]string, lim runtime.Limits) error {
	pvcs := r.c.CoreV1().PersistentVolumeClaims(ns)
	have, err := pvcs.Get(ctx, claimName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = pvcs.Create(ctx, codeClaim(ns, labels, lim, r.set.StorageClass), metav1.CreateOptions{FieldManager: fieldManager})
		if err == nil {
			return nil
		}
		if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create code volume: %w", err)
		}
		have, err = pvcs.Get(ctx, claimName, metav1.GetOptions{})
	}
	if err != nil {
		return fmt.Errorf("get code volume: %w", err)
	}
	patch := labelPatch(have.Labels, labels)
	if patch == nil {
		return nil
	}
	if _, err := pvcs.Patch(ctx, claimName, types.MergePatchType, patch, metav1.PatchOptions{FieldManager: fieldManager}); err != nil {
		return fmt.Errorf("relabel code volume: %w", err)
	}
	return nil
}

// labelPatch is the JSON merge patch that turns have into want for the
// labels the runner sets (want's keys, LabelTask and LabelPool); nil when
// nothing differs. Other labels are left alone.
func labelPatch(have, want map[string]string) []byte {
	change := map[string]any{}
	for k, v := range want {
		if have[k] != v {
			change[k] = v
		}
	}
	for _, k := range []string{runtime.LabelTask, runtime.LabelPool} {
		if _, ok := have[k]; ok && want[k] == "" {
			change[k] = nil
		}
	}
	if len(change) == 0 {
		return nil
	}
	b, _ := json.Marshal(map[string]any{"metadata": map[string]any{"labels": change}}) // strings only: cannot fail
	return b
}

// volumeContainer is the "code" init container of a service pod with code.
func (p podParts) volumeContainer() *corev1ac.ContainerApplyConfiguration {
	envs := env("CODE_URL", p.spec.CodeURL, "PREPARED_URL", p.spec.PreparedURL, "SERVICE", p.svc.Name)
	if p.spec.CodeVersion != "" {
		envs = append(envs, env("CODE_VERSION", p.spec.CodeVersion)...)
	}
	if p.svc.PersistentHome {
		envs = append(envs, env("PERSISTENT_HOME", "1")...)
	}
	envs = append(envs, corev1ac.EnvVar().WithName("HOSTNAME").WithValueFrom(
		corev1ac.EnvVarSource().WithFieldRef(corev1ac.ObjectFieldSelector().WithFieldPath("metadata.name"))))
	mounts := []*corev1ac.VolumeMountApplyConfiguration{mount("code", volDir)}
	if !p.svc.PersistentHome {
		mounts = append(mounts, mount("home", packDir+"/home"))
	}
	return hardenedContainer(corev1ac.Container().
		WithName("code").
		WithImage(p.helper).
		WithCommand("sh", "-c", volumeScript).
		WithEnv(envs...).
		WithVolumeMounts(mounts...).
		WithResources(resources(p.initMem(), p.initCPU(), min(50, p.initCPU()), p.sh.DiskMiB, min(64, p.sh.DiskMiB))))
}

// serviceMounts are the app container's volumes: the code volume's "code"
// folder at /code (unless NoCode), its "home/<service>" folder or the home
// emptyDir at $HOME, and tmp.
func serviceMounts(svc runtime.Service) []*corev1ac.VolumeMountApplyConfiguration {
	if svc.NoCode {
		return workMounts(false)
	}
	home := mount("home", homeDir)
	if svc.PersistentHome {
		home = mount("code", homeDir).WithSubPath("home/" + svc.Name)
	}
	return []*corev1ac.VolumeMountApplyConfiguration{mount("code", codeDir).WithSubPath("code"), home, mount("tmp", tmpDir)}
}
