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
allowed "$ns" apply_namespace "$ns" '{ pod-security.kubernetes.io/enforce: restricted, pod-security.kubernetes.io/enforce-version: latest }'
refused "binding the task role to another account in $ns" rolebinding other shiplog-runner-task default
denied "binding the admin role in $ns" rolebinding admin admin shiplog-runner
allowed "binding the task role to the runner in $ns" rolebinding shiplog-runner-task shiplog-runner-task shiplog-runner
allowed "quota in $ns" kubectl $as -n "$ns" create quota q --hard=pods=1
refused "NodePort Service in $ns" kubectl $as -n "$ns" create service nodeport np --tcp=80
refused "ClusterIP Service with externalIPs in $ns" service ext '  externalIPs: [1.2.3.4]'
allowed "ClusterIP Service in $ns" kubectl $as -n "$ns" create service clusterip web --tcp=80
refused "dropping Pod Security from $ns" kubectl $as label namespace "$ns" pod-security.kubernetes.io/enforce-
allowed "deleting $ns" kubectl $as delete namespace "$ns" --wait=false

[ "$fail" = 0 ] && echo "admission policy holds" || { echo "admission policy check failed"; exit 1; }
