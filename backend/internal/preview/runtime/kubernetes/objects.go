package kubernetes

import (
	"maps"
	"path"
	"slices"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	networkingv1ac "k8s.io/client-go/applyconfigurations/networking/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"

	"github.com/nayanjaiswal1/shiplog/backend/internal/preview/runtime"
)

const (
	fieldManager = "shiplog-runner"
	policyName   = "default"
	quotaName    = "limits"
	limitsName   = "defaults"

	labelPodSecurity        = "pod-security.kubernetes.io/enforce"
	labelPodSecurityVersion = "pod-security.kubernetes.io/enforce-version"

	// taskRole is the ClusterRole (deploy/runner/rbac.yaml) holding the
	// runner's rights inside a task namespace; each namespace binds it to
	// runnerAccount with a RoleBinding of the same name, so the runner reads
	// and writes nothing outside its own namespaces.
	taskRole      = "shiplog-runner-task"
	runnerAccount = "shiplog-runner"
	labelNSName   = "kubernetes.io/metadata.name"

	codeDir = "/code"
	homeDir = "/home/sl"
	tmpDir  = "/tmp"
	// packDir holds the code and home volumes a second time, as "code" and
	// "home", where the prepared archive is unpacked and the upload packed.
	packDir = "/pack"

	// labelJob names the Job a pod or Secret belongs to.
	labelJob = "shiplog.dev/job"
	// labelDataPart marks the shared data pods (deploy/data) task pods may reach.
	labelDataPart = "app.kubernetes.io/part-of"
	dataPartOf    = "shiplog-data"

	userID int64 = 1000

	// Init containers are small; they count once per pod (the larger of
	// init and app containers), so they do not add to the namespace sum.
	initMemoryMiB = 64
	initCPUMilli  = 200

	// Tries of the wait-for-rules loop, about 0.1 s apart (1 s when the
	// rules drop instead of reject). Task pods give up after about a minute
	// so a cluster without enforced rules fails the task with a clear
	// reason; the start-up probe pod has to fit in CheckIsolation's 90 s.
	waitTriesTask  = 600
	waitTriesProbe = 300
)

// blockedRanges are never reachable from a task pod, except for the
// explicit kube-dns, runner and same-namespace rules.
var blockedRanges = []string{
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
	"169.254.0.0/16", "127.0.0.0/8", "0.0.0.0/8",
}

// waitForRulesScript waits until the Kubernetes API service is refused
// five times in a row (proven on k3s in 0.2b): network policies start a
// moment after a pod, so the real containers wait for them. Inputs come
// from the environment so nothing is quoted into the script.
const waitForRulesScript = `ok=0
n=0
while [ "$ok" -lt 5 ]; do
  n=$((n+1))
  if [ "$n" -gt "$MAX_TRIES" ]; then
    echo "network rules not enforced: $API_HOST:$API_PORT still reachable after $MAX_TRIES tries" >&2
    exit 1
  fi
  if nc -z -w 1 "$API_HOST" "$API_PORT" </dev/null >/dev/null 2>&1; then ok=0; else ok=$((ok+1)); fi
  sleep 0.1
done
echo "network rules active after $n tries"
`

// codeScript unpacks the prepared archive, when there is one, into /code
// and $HOME (its top folders "code/" and "home/" land on those volumes
// under /pack), then the task's code over it into /code. A short or broken
// download fails gzip, so the pipes need no pipefail.
const codeScript = `set -e
if [ -n "${PREPARED_URL:-}" ]; then
  wget -q -O - "$PREPARED_URL" | tar xzf - -C ` + packDir + `
fi
wget -q -O - "$CODE_URL" | tar xzf - --strip-components=1 -C ` + codeDir + `
`

// uploadScript packs what a Job's Run added: every file under /code that
// the code archive does not hold, as "code/...", and all of $HOME, as
// "home/...", streamed to UPLOAD_URL as a gzip tar. curl -T - sends it
// chunked; --data-binary @- would hold the whole archive in memory first.
// A failed tar (no pipefail in sh) leaves a truncated gzip, which the
// runner's check refuses. ponytail: a file name with a newline breaks the
// line-based lists; the runner's check then refuses or misses that file.
// Folders get u+rwx: Go's module cache is read-only, and busybox tar cannot
// unpack files into a read-only folder, nor rm empty one.
const uploadScript = `set -e
export LC_ALL=C
curl -fsS "$CODE_URL" | tar tzf - > /tmp/code-names
sed -e 's|^[^/]*/||' -e 's|/$||' -e '/^$/d' /tmp/code-names | sort -u > /tmp/code-files
cd ` + packDir + `/code
find . ! -type d | sed 's|^\./||' | sort -u > /tmp/all-files
comm -23 /tmp/all-files /tmp/code-files | sed 's|^|code/|' > /tmp/pack-list
echo home >> /tmp/pack-list
find ` + packDir + `/home -type d ! -perm -u=rwx -exec chmod u+rwx {} +
tar czf - -C ` + packDir + ` -T /tmp/pack-list | curl -fsS -X POST -T - -H 'Content-Type: application/gzip' "$UPLOAD_URL"
`

// probeScript is the start-up isolation check: wait-for-rules must finish
// (exit 1 if the API stays reachable), then a control connection to
// kube-dns must work, proving the tool itself can connect (exit 2).
const probeScript = waitForRulesScript + `if ! nc -z -w 3 "$DNS_HOST" "$DNS_PORT" </dev/null >/dev/null 2>&1; then
  echo "control check failed: kube-dns $DNS_HOST:$DNS_PORT not reachable" >&2
  exit 2
fi
`

// hostPort is a TCP address inside the cluster.
type hostPort struct {
	Host string
	Port int32
}

func labelsFor(instance, task string) map[string]string {
	return map[string]string{
		runtime.LabelManagedBy: runtime.ManagedBy,
		runtime.LabelInstance:  instance,
		runtime.LabelTask:      task,
	}
}

func serviceLabels(instance, task, service string) map[string]string {
	l := labelsFor(instance, task)
	l[runtime.LabelService] = service
	return l
}

func mib(n int) resource.Quantity   { return *resource.NewQuantity(int64(n)<<20, resource.BinarySI) }
func milli(n int) resource.Quantity { return *resource.NewMilliQuantity(int64(n), resource.DecimalSI) }
func count(n int) resource.Quantity { return *resource.NewQuantity(int64(n), resource.DecimalSI) }

func namespaceAC(name string, labels map[string]string) *corev1ac.NamespaceApplyConfiguration {
	l := maps.Clone(labels)
	l[labelPodSecurity] = "restricted"
	l[labelPodSecurityVersion] = "latest"
	return corev1ac.Namespace(name).WithLabels(l)
}

func roleBindingAC(ns string, labels map[string]string, runnerNS string) *rbacv1ac.RoleBindingApplyConfiguration {
	return rbacv1ac.RoleBinding(taskRole, ns).WithLabels(labels).
		WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup(rbacv1.GroupName).WithKind("ClusterRole").WithName(taskRole)).
		WithSubjects(rbacv1ac.Subject().WithKind(rbacv1.ServiceAccountKind).WithName(runnerAccount).WithNamespace(runnerNS))
}

// noCodeShare is the CPU and disk of a NoCode Job's pod (the push Job): a
// bundle of up to 500 MiB and the repo made from it fit its home and tmp.
var noCodeShare = share{CPUMilli: 500, DiskMiB: 4096}

// dataParts: a NoCode service (a data container) gets 1/dataParts of the
// limits, whatever runs beside it. Its data lives in its pod, so a share
// that moved with the number of pods would restart it and lose the data.
// ponytail: a fixed split; a task has at most three (Postgres, MinIO,
// Redis), so at least 5/8 of the limits is left for the code.
const dataParts = 8

// shares splits the limits: data is a NoCode service's fixed part, code
// what each other pod gets of the rest. NoCode Jobs are not counted: they
// run in the quota's headroom.
func shares(lim runtime.Limits, s runtime.Spec) (code, data share) {
	total := share{CPUMilli: lim.CPUMilli, DiskMiB: ephemeralMiB(lim)}
	data = share{CPUMilli: total.CPUMilli / dataParts, DiskMiB: total.DiskMiB / dataParts}
	n := 0
	for _, svc := range s.Services {
		if svc.NoCode {
			total.CPUMilli -= data.CPUMilli
			total.DiskMiB -= data.DiskMiB
		} else {
			n++
		}
	}
	for _, j := range s.Jobs {
		if !j.NoCode {
			n++
		}
	}
	n = max(n, 1)
	return share{CPUMilli: total.CPUMilli / n, DiskMiB: total.DiskMiB / n}, data
}

// quotaAC is the namespace's quota: the task's limits plus the headroom of
// one NoCode Job (runtime.NoCodeMemoryMiB and noCodeShare).
func quotaAC(ns string, labels map[string]string, lim runtime.Limits) *corev1ac.ResourceQuotaApplyConfiguration {
	mem, cpu, disk := lim.MemoryMiB+runtime.NoCodeMemoryMiB, lim.CPUMilli+noCodeShare.CPUMilli, ephemeralMiB(lim)+noCodeShare.DiskMiB
	return corev1ac.ResourceQuota(quotaName, ns).WithLabels(labels).
		WithSpec(corev1ac.ResourceQuotaSpec().WithHard(corev1.ResourceList{
			corev1.ResourceLimitsMemory:             mib(mem),
			corev1.ResourceRequestsMemory:           mib(mem),
			corev1.ResourceLimitsCPU:                milli(cpu),
			corev1.ResourceRequestsCPU:              milli(cpu),
			corev1.ResourceLimitsEphemeralStorage:   mib(disk),
			corev1.ResourceRequestsEphemeralStorage: mib(disk),
			corev1.ResourceRequestsStorage:          mib(claimMiB(lim)),
			corev1.ResourcePods:                     count(lim.Pods),
			corev1.ResourceServicesLoadBalancers:    count(0),
			corev1.ResourceServicesNodePorts:        count(0),
			corev1.ResourcePersistentVolumeClaims:   count(1),
		}))
}

// limitRangeAC fills in resources for a container that names none (the
// quota refuses such a pod otherwise). The runner's own pods always set them.
func limitRangeAC(ns string, labels map[string]string) *corev1ac.LimitRangeApplyConfiguration {
	return corev1ac.LimitRange(limitsName, ns).WithLabels(labels).
		WithSpec(corev1ac.LimitRangeSpec().WithLimits(corev1ac.LimitRangeItem().
			WithType(corev1.LimitTypeContainer).
			WithDefault(corev1.ResourceList{
				corev1.ResourceMemory:           mib(256),
				corev1.ResourceCPU:              milli(250),
				corev1.ResourceEphemeralStorage: mib(1024),
			}).
			WithDefaultRequest(corev1.ResourceList{
				corev1.ResourceMemory:           mib(64),
				corev1.ResourceCPU:              milli(50),
				corev1.ResourceEphemeralStorage: mib(64),
			})))
}

func tcpPort(p int32) *networkingv1ac.NetworkPolicyPortApplyConfiguration {
	return networkingv1ac.NetworkPolicyPort().WithProtocol(corev1.ProtocolTCP).WithPort(intstr.FromInt32(p))
}

// networkPolicyAC is the task's "default" rule. Task pods reach the runner
// pods on the code port and, with a GatewayPort, the model gateway's port.
// With a DataNamespace, task pods may also reach the shared data pods
// there, on 5432 and 9000 only.
func networkPolicyAC(ns string, labels map[string]string, set Settings) *networkingv1ac.NetworkPolicyApplyConfiguration {
	sameNS := networkingv1ac.NetworkPolicyPeer().WithPodSelector(metav1ac.LabelSelector())
	runner := networkingv1ac.NetworkPolicyPeer().
		WithNamespaceSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{labelNSName: set.RunnerNamespace})).
		WithPodSelector(metav1ac.LabelSelector().WithMatchLabels(set.RunnerLabels))
	dns := networkingv1ac.NetworkPolicyPeer().
		WithNamespaceSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{labelNSName: "kube-system"})).
		WithPodSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{"k8s-app": "kube-dns"}))
	internet := networkingv1ac.NetworkPolicyPeer().
		WithIPBlock(networkingv1ac.IPBlock().WithCIDR("0.0.0.0/0").WithExcept(blockedRanges...))

	runnerPorts := []*networkingv1ac.NetworkPolicyPortApplyConfiguration{tcpPort(int32(set.CodePort))}
	if set.GatewayPort != 0 {
		runnerPorts = append(runnerPorts, tcpPort(int32(set.GatewayPort)))
	}
	egress := []*networkingv1ac.NetworkPolicyEgressRuleApplyConfiguration{
		networkingv1ac.NetworkPolicyEgressRule().WithTo(dns).WithPorts(
			networkingv1ac.NetworkPolicyPort().WithProtocol(corev1.ProtocolUDP).WithPort(intstr.FromInt32(53)),
			tcpPort(53),
		),
		networkingv1ac.NetworkPolicyEgressRule().WithTo(runner).WithPorts(runnerPorts...),
		networkingv1ac.NetworkPolicyEgressRule().WithTo(sameNS),
		networkingv1ac.NetworkPolicyEgressRule().WithTo(internet),
	}
	if set.DataNamespace != "" {
		data := networkingv1ac.NetworkPolicyPeer().
			WithNamespaceSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{labelNSName: set.DataNamespace})).
			WithPodSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{labelDataPart: dataPartOf}))
		egress = append(egress, networkingv1ac.NetworkPolicyEgressRule().WithTo(data).WithPorts(tcpPort(5432), tcpPort(9000)))
	}

	return networkingv1ac.NetworkPolicy(policyName, ns).WithLabels(labels).
		WithSpec(networkingv1ac.NetworkPolicySpec().
			WithPodSelector(metav1ac.LabelSelector()).
			WithPolicyTypes(networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress).
			WithIngress(
				networkingv1ac.NetworkPolicyIngressRule().WithFrom(sameNS),
				networkingv1ac.NetworkPolicyIngressRule().WithFrom(runner),
			).
			WithEgress(egress...))
}

func serviceAC(ns string, labels map[string]string, svc runtime.Service) *corev1ac.ServiceApplyConfiguration {
	p := int32(svc.Port)
	return corev1ac.Service(svc.Name, ns).WithLabels(labels).
		WithSpec(corev1ac.ServiceSpec().
			WithType(corev1.ServiceTypeClusterIP).
			WithSelector(labels).
			WithPorts(corev1ac.ServicePort().WithName("http").WithProtocol(corev1.ProtocolTCP).
				WithPort(p).WithTargetPort(intstr.FromInt32(p))))
}

// hardenedPod sets the pod-level settings every pod of the runner gets.
func hardenedPod(spec *corev1ac.PodSpecApplyConfiguration) *corev1ac.PodSpecApplyConfiguration {
	return spec.
		WithAutomountServiceAccountToken(false).
		WithEnableServiceLinks(false).
		WithSecurityContext(corev1ac.PodSecurityContext().
			WithRunAsNonRoot(true).
			WithRunAsUser(userID).
			WithRunAsGroup(userID).
			WithFSGroup(userID).
			WithSeccompProfile(corev1ac.SeccompProfile().WithType(corev1.SeccompProfileTypeRuntimeDefault)))
}

// hardenedContainer sets what every container gets: no privilege, no
// capabilities, and its last log lines as the termination message on error.
func hardenedContainer(c *corev1ac.ContainerApplyConfiguration) *corev1ac.ContainerApplyConfiguration {
	return c.WithTerminationMessagePolicy(corev1.TerminationMessageFallbackToLogsOnError).WithSecurityContext(corev1ac.SecurityContext().
		WithAllowPrivilegeEscalation(false).
		WithCapabilities(corev1ac.Capabilities().WithDrop("ALL")))
}

func resources(memMiB, cpuMilli, cpuReq, diskMiB, diskReq int) *corev1ac.ResourceRequirementsApplyConfiguration {
	return corev1ac.ResourceRequirements().
		WithRequests(corev1.ResourceList{
			corev1.ResourceMemory:           mib(memMiB),
			corev1.ResourceCPU:              milli(cpuReq),
			corev1.ResourceEphemeralStorage: mib(diskReq),
		}).
		WithLimits(corev1.ResourceList{
			corev1.ResourceMemory:           mib(memMiB),
			corev1.ResourceCPU:              milli(cpuMilli),
			corev1.ResourceEphemeralStorage: mib(diskMiB),
		})
}

func env(pairs ...string) []*corev1ac.EnvVarApplyConfiguration {
	out := make([]*corev1ac.EnvVarApplyConfiguration, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, corev1ac.EnvVar().WithName(pairs[i]).WithValue(pairs[i+1]))
	}
	return out
}

func waitForRulesContainer(image string, api hostPort, tries, memMiB, cpuMilli, diskMiB int) *corev1ac.ContainerApplyConfiguration {
	return hardenedContainer(corev1ac.Container().
		WithName("wait-for-rules").
		WithImage(image).
		WithCommand("sh", "-c", waitForRulesScript).
		WithEnv(env("API_HOST", api.Host, "API_PORT", strconv.Itoa(int(api.Port)), "MAX_TRIES", strconv.Itoa(tries))...).
		WithResources(resources(memMiB, cpuMilli, min(50, cpuMilli), diskMiB, min(64, diskMiB))))
}

// share is one pod's part of the namespace limits; validate makes sure
// every part is large enough. The disk part is of the ephemeral half, the
// code volume holds the other.
type share struct {
	CPUMilli int
	DiskMiB  int
}

func mount(volume, at string) *corev1ac.VolumeMountApplyConfiguration {
	return corev1ac.VolumeMount().WithName(volume).WithMountPath(at)
}

// workMounts are the volumes of a container that runs the project's
// commands; code is false for a NoCode service.
func workMounts(code bool) []*corev1ac.VolumeMountApplyConfiguration {
	m := []*corev1ac.VolumeMountApplyConfiguration{mount("home", homeDir), mount("tmp", tmpDir)}
	if code {
		m = append([]*corev1ac.VolumeMountApplyConfiguration{mount("code", codeDir)}, m...)
	}
	return m
}

// homeEnv is HOME followed by the given variables, sorted; a HOME among them
// replaces the default.
func homeEnv(vars map[string]string) []*corev1ac.EnvVarApplyConfiguration {
	envs := env("HOME", homeDir)
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		if k == "HOME" {
			envs[0].WithValue(vars[k])
			continue
		}
		envs = append(envs, corev1ac.EnvVar().WithName(k).WithValue(vars[k]))
	}
	return envs
}

// podParts are the settings shared by a service's and a Job's pod.
type podParts struct {
	spec    runtime.Spec
	api     hostPort
	helper  string
	sh      share
	memMiB  int  // the pod's main container memory
	code    bool // has the code volume and code init container
	prepare bool // the code init container also unpacks Spec.PreparedURL
	// svc is set for a service's pod: with code it mounts the task's code
	// volume (volume.go) instead of a per-pod code emptyDir.
	svc *runtime.Service
}

func (p podParts) initCPU() int { return min(initCPUMilli, p.sh.CPUMilli) }
func (p podParts) initMem() int { return min(initMemoryMiB, p.memMiB) }

// podSpec is the hardened pod with its volumes and init containers
// (wait-for-rules, then code when the pod has code); callers add the rest.
// Each emptyDir may take the pod's whole disk share: the kubelet counts
// them all against the pod's ephemeral-storage limit, the same share.
func (p podParts) podSpec() *corev1ac.PodSpecApplyConfiguration {
	inits := []*corev1ac.ContainerApplyConfiguration{
		waitForRulesContainer(p.helper, p.api, waitTriesTask, p.initMem(), p.initCPU(), p.sh.DiskMiB),
	}
	vols := []*corev1ac.VolumeApplyConfiguration{
		corev1ac.Volume().WithName("tmp").WithEmptyDir(corev1ac.EmptyDirVolumeSource().WithSizeLimit(mib(p.sh.DiskMiB))),
	}
	if p.svc == nil || !p.svc.PersistentHome {
		vols = append([]*corev1ac.VolumeApplyConfiguration{
			corev1ac.Volume().WithName("home").WithEmptyDir(corev1ac.EmptyDirVolumeSource().WithSizeLimit(mib(p.sh.DiskMiB))),
		}, vols...)
	}
	if p.code && p.svc != nil {
		inits = append(inits, p.volumeContainer())
		vols = append([]*corev1ac.VolumeApplyConfiguration{
			corev1ac.Volume().WithName("code").WithPersistentVolumeClaim(corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(claimName)),
		}, vols...)
	} else if p.code {
		envs := env("CODE_URL", p.spec.CodeURL)
		mounts := []*corev1ac.VolumeMountApplyConfiguration{mount("code", codeDir)}
		if p.prepare && p.spec.PreparedURL != "" {
			envs = append(envs, env("PREPARED_URL", p.spec.PreparedURL)...)
			mounts = append(mounts, mount("code", packDir+"/code"), mount("home", packDir+"/home"))
		}
		inits = append(inits, hardenedContainer(corev1ac.Container().
			WithName("code").
			WithImage(p.helper).
			WithCommand("sh", "-c", codeScript).
			WithEnv(envs...).
			WithVolumeMounts(mounts...).
			WithResources(p.unpackResources())))
		vols = append([]*corev1ac.VolumeApplyConfiguration{
			corev1ac.Volume().WithName("code").WithEmptyDir(corev1ac.EmptyDirVolumeSource().WithSizeLimit(mib(p.sh.DiskMiB))),
		}, vols...)
	}
	return hardenedPod(corev1ac.PodSpec()).WithInitContainers(inits...).WithVolumes(vols...)
}

// unpackResources are the code init container's: gigabytes of packages to
// unpack, so it gets the pod's whole CPU share and room for the page cache. It ends before the main
// container starts, so that adds nothing to the pod's limits.
func (p podParts) unpackResources() *corev1ac.ResourceRequirementsApplyConfiguration {
	return resources(min(512, p.memMiB), p.sh.CPUMilli, min(50, p.sh.CPUMilli), p.sh.DiskMiB, min(64, p.sh.DiskMiB))
}

// mainResources are the limits of a container running the project's
// commands.
func (p podParts) mainResources() *corev1ac.ResourceRequirementsApplyConfiguration {
	return resources(p.memMiB, p.sh.CPUMilli, min(100, p.sh.CPUMilli), p.sh.DiskMiB, min(64, p.sh.DiskMiB))
}

// deploymentAC is a service's Deployment; selector is a subset of labels
// (selectorLabels). A Port 0 service (the agent) has no port and no
// probes: it is ready once its container runs. Spec.Asleep scales a
// service with code to zero; a NoCode one (data in its pod) keeps running.
func deploymentAC(ns string, labels, selector map[string]string, svc runtime.Service, parts podParts) *appsv1ac.DeploymentApplyConfiguration {
	replicas := int32(1)
	if parts.spec.Asleep && !svc.NoCode {
		replicas = 0
	}
	port := int32(svc.Port)

	var handler func(*corev1ac.ProbeApplyConfiguration) *corev1ac.ProbeApplyConfiguration
	if svc.ReadyPath != "" {
		handler = func(p *corev1ac.ProbeApplyConfiguration) *corev1ac.ProbeApplyConfiguration {
			return p.WithHTTPGet(corev1ac.HTTPGetAction().WithPath(svc.ReadyPath).WithPort(intstr.FromInt32(port)))
		}
	} else {
		handler = func(p *corev1ac.ProbeApplyConfiguration) *corev1ac.ProbeApplyConfiguration {
			return p.WithTCPSocket(corev1ac.TCPSocketAction().WithPort(intstr.FromInt32(port)))
		}
	}
	const period = 5
	startupTries := int32((svc.ReadySecs + period - 1) / period)

	dir := "/"
	if !svc.NoCode {
		dir = path.Join(codeDir, svc.Dir)
	}
	main := hardenedContainer(corev1ac.Container().
		WithName("app").
		WithImage(svc.Image).
		WithCommand("sh", "-c", svc.Run).
		WithWorkingDir(dir).
		WithEnv(homeEnv(svc.Env)...).
		WithVolumeMounts(serviceMounts(svc)...).
		WithResources(parts.mainResources()))
	if port != 0 {
		main.WithPorts(corev1ac.ContainerPort().WithName("http").WithContainerPort(port).WithProtocol(corev1.ProtocolTCP)).
			WithReadinessProbe(handler(corev1ac.Probe()).WithPeriodSeconds(period).WithFailureThreshold(3)).
			WithStartupProbe(handler(corev1ac.Probe()).WithPeriodSeconds(period).WithFailureThreshold(startupTries))
	}

	return appsv1ac.Deployment(svc.Name, ns).WithLabels(labels).
		WithSpec(appsv1ac.DeploymentSpec().
			WithReplicas(replicas).
			WithStrategy(appsv1ac.DeploymentStrategy().WithType(appsv1.RecreateDeploymentStrategyType)).
			WithSelector(metav1ac.LabelSelector().WithMatchLabels(selector)).
			WithTemplate(corev1ac.PodTemplateSpec().WithLabels(labels).WithSpec(parts.podSpec().WithContainers(main))))
}

// probePodAC is the CheckIsolation pod: the wait-for-rules loop, bounded,
// then a control connection to kube-dns.
func probePodAC(ns string, labels map[string]string, image string, api, dns hostPort) *corev1ac.PodApplyConfiguration {
	c := waitForRulesContainer(image, api, waitTriesProbe, 32, 100, 64).
		WithName("probe").
		WithCommand("sh", "-c", probeScript).
		WithEnv(env("DNS_HOST", dns.Host, "DNS_PORT", strconv.Itoa(int(dns.Port)))...)
	return corev1ac.Pod("probe", ns).WithLabels(labels).
		WithSpec(hardenedPod(corev1ac.PodSpec()).
			WithRestartPolicy(corev1.RestartPolicyNever).
			WithContainers(c))
}
