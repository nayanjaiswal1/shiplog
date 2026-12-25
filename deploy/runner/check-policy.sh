#!/bin/sh
# Proves the admission policy holds for the runner's ServiceAccount. Run as a cluster admin
# (it impersonates the runner) after admission.yaml and the shiplog-runner-instance ConfigMap
# are applied: deploy/runner/check-policy.sh <instance>
# Leaves nothing behind: it deletes the namespaces it creates.
set -eu
inst=${1:?usage: check-policy.sh <instance>}
as=--as=system:serviceaccount:shiplog-runner:shiplog-runner
ns="sl-$inst-policycheck"
fail=0

refused() { # what, command...: the command must fail with the policy's message
  what=$1; shift
  if out=$("$@" 2>&1); then echo "FAIL: allowed: $what"; fail=1
  elif echo "$out" | grep -q "ValidatingAdmissionPolicy 'shiplog-runner'"; then echo "ok: refused by the policy: $what"
  else echo "FAIL: refused, but not by the policy: $what: $out"; fail=1; fi
}
denied() { # what, command...: refused by RBAC or the policy; must never succeed
  what=$1; shift
  if "$@" >/dev/null 2>&1; then echo "FAIL: allowed: $what"; fail=1; else echo "ok: refused: $what"; fi
}
allowed() { # retried for a few seconds: a new RoleBinding authorizes a moment after it exists
  what=$1; shift
  n=0
  until out=$("$@" 2>&1); do
    n=$((n+1))
    if [ "$n" -ge 10 ]; then echo "FAIL: refused: $what: $out"; fail=1; return; fi
    sleep 1
  done
  echo "ok: allowed: $what"
}
service() { # name, extra spec lines
  printf 'apiVersion: v1\nkind: Service\nmetadata: { name: %s, namespace: %s }\nspec:\n  ports: [{ port: 80 }]\n%s\n' "$1" "$ns" "$2" | kubectl $as apply --server-side --force-conflicts --field-manager=shiplog-runner -f -
}
rolebinding() { # name, role, subject name
  printf 'apiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata: { name: %s, namespace: %s }\nroleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: %s }\nsubjects: [{ kind: ServiceAccount, name: %s, namespace: shiplog-runner }]\n' "$1" "$ns" "$2" "$3" | kubectl $as apply --server-side --force-conflicts --field-manager=shiplog-runner -f -
}
claim() { # namespace, name: a 1 MiB PersistentVolumeClaim, created as the runner
  printf 'apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata: { name: %s, namespace: %s }\nspec:\n  accessModes: [ReadWriteOnce]\n  resources: { requests: { storage: 1Mi } }\n' "$2" "$1" | kubectl $as create -f -
}
apply_namespace() { # name, labels (flow mapping), applied as the runner
  printf 'apiVersion: v1\nkind: Namespace\nmetadata: { name: %s, labels: %s }\n' "$1" "$2" | kubectl $as apply --server-side --force-conflicts --field-manager=shiplog-runner -f -
}

kubectl delete namespace shiplog-policy-victim "$ns" --ignore-not-found --wait=true >/dev/null
kubectl create namespace shiplog-policy-victim >/dev/null
trap 'kubectl delete namespace shiplog-policy-victim "$ns" --ignore-not-found --wait=false >/dev/null' EXIT

refused 'namespace "other"' kubectl $as create namespace other
refused 'namespace with the prefix of another instance' kubectl $as create namespace "sl-x$inst-a"
# Outside the runner's own namespaces it holds no namespaced rights at all.
denied 'quota in "default"' kubectl $as -n default create quota x --hard=pods=1
denied 'configmap in "default"' kubectl $as -n default create configmap x
denied 'reading pods in "kube-system"' kubectl $as -n kube-system get pods
denied 'reading deployments cluster-wide' kubectl $as get deployments -A
denied 'reading secrets cluster-wide' kubectl $as get secrets -A
refused 'deleting namespace "shiplog-policy-victim"' kubectl $as delete namespace shiplog-policy-victim --wait=false
refused "$ns without Pod Security restricted" apply_namespace "$ns" '{}'
refused "$ns with an old Pod Security version" apply_namespace "$ns" '{ pod-security.kubernetes.io/enforce: restricted, pod-security.kubernetes.io/enforce-version: v1.0 }'
allowed "$ns as a waiting workspace" apply_namespace "$ns" '{ pod-security.kubernetes.io/enforce: restricted, pod-security.kubernetes.io/enforce-version: latest, shiplog.dev/pool: p }'
# Milestone 6: a task takes the waiting workspace by swapping its label.
allowed "swapping the pool label for a task's on $ns" apply_namespace "$ns" '{ pod-security.kubernetes.io/enforce: restricted, pod-security.kubernetes.io/enforce-version: latest, shiplog.dev/task: t }'
refused 'labelling namespace "shiplog-policy-victim"' kubectl $as label namespace shiplog-policy-victim shiplog.dev/task=t
refused "binding the task role to another account in $ns" rolebinding other shiplog-runner-task default
denied "binding the admin role in $ns" rolebinding admin admin shiplog-runner
allowed "binding the task role to the runner in $ns" rolebinding shiplog-runner-task shiplog-runner-task shiplog-runner
allowed "quota in $ns" kubectl $as -n "$ns" create quota q --hard=pods=1
refused "NodePort Service in $ns" kubectl $as -n "$ns" create service nodeport np --tcp=80
refused "ClusterIP Service with externalIPs in $ns" service ext '  externalIPs: [1.2.3.4]'
allowed "ClusterIP Service in $ns" kubectl $as -n "$ns" create service clusterip web --tcp=80
# Jobs and their Secrets: created and deleted in the runner's namespaces, Secrets never read.
allowed "Job in $ns" kubectl $as -n "$ns" create job j --image=busybox:1.37 -- true
allowed "reading Jobs in $ns" kubectl $as -n "$ns" get jobs
allowed "Secret in $ns" kubectl $as -n "$ns" create secret generic s --from-literal=K=v
denied "reading a Secret in $ns" kubectl $as -n "$ns" get secret s
denied "listing Secrets in $ns" kubectl $as -n "$ns" get secrets
denied "changing a Secret in $ns" kubectl $as -n "$ns" label secret s x=y
allowed "deleting a Secret in $ns" kubectl $as -n "$ns" delete secret s
allowed "deleting a Job in $ns" kubectl $as -n "$ns" delete job j --cascade=background
denied "Secret in \"default\"" kubectl $as -n default create secret generic x --from-literal=K=v
denied "Job in \"default\"" kubectl $as -n default create job x --image=busybox:1.37 -- true
# The code volume and exec (milestone 2): only in the runner's namespaces.
allowed "PersistentVolumeClaim in $ns" claim "$ns" code
allowed "reading PersistentVolumeClaims in $ns" kubectl $as -n "$ns" get pvc
allowed "labelling the PersistentVolumeClaim in $ns" kubectl $as -n "$ns" label pvc code shiplog.dev/pool=p
allowed "swapping the PersistentVolumeClaim's pool label for a task's in $ns" kubectl $as -n "$ns" label pvc code shiplog.dev/pool- shiplog.dev/task=t
# An unbound claim's spec is refused by the API server itself before the policy sees it, so
# either may answer here; the policy's own rule holds for a bound one.
denied "resizing the PersistentVolumeClaim in $ns" kubectl $as -n "$ns" patch pvc code -p '{"spec":{"resources":{"requests":{"storage":"2Mi"}}}}'
allowed "deleting a PersistentVolumeClaim in $ns" kubectl $as -n "$ns" delete pvc code --wait=false
denied 'PersistentVolumeClaim in "default"' claim default x
denied 'PersistentVolumeClaim in "shiplog-policy-victim"' claim shiplog-policy-victim x
denied 'reading PersistentVolumeClaims cluster-wide' kubectl $as get pvc -A
denied 'reading PersistentVolumes' kubectl $as get pv
# Asleep (milestone 6): Deployments are scaled by patching replicas.
allowed "Deployment in $ns" kubectl $as -n "$ns" create deployment d --image=busybox:1.37 --replicas=1 -- sleep 600
allowed "scaling the Deployment to zero in $ns" kubectl $as -n "$ns" patch deployment d -p '{"spec":{"replicas":0}}'
allowed "scaling the Deployment back in $ns" kubectl $as -n "$ns" patch deployment d -p '{"spec":{"replicas":1}}'
kubectl -n shiplog-policy-victim create deployment victim-d --image=busybox:1.37 --replicas=0 -- sleep 600 >/dev/null
denied 'scaling a Deployment in "shiplog-policy-victim"' kubectl $as -n shiplog-policy-victim patch deployment victim-d -p '{"spec":{"replicas":1}}'
kubectl -n shiplog-policy-victim run victim --image=busybox:1.37 --restart=Never -- sleep 600 >/dev/null
kubectl -n shiplog-policy-victim wait --for=condition=Ready pod/victim --timeout=120s >/dev/null
denied 'exec into a pod in "shiplog-policy-victim"' kubectl $as -n shiplog-policy-victim exec victim -- true
refused "dropping Pod Security from $ns" kubectl $as label namespace "$ns" pod-security.kubernetes.io/enforce-
allowed "deleting $ns" kubectl $as delete namespace "$ns" --wait=false

[ "$fail" = 0 ] && echo "admission policy holds" || { echo "admission policy check failed"; exit 1; }
