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
allowed() {
  what=$1; shift
  if out=$("$@" 2>&1); then echo "ok: allowed: $what"; else echo "FAIL: refused: $what: $out"; fail=1; fi
}
apply_namespace() { # name, labels (flow mapping), applied as the runner
  printf 'apiVersion: v1\nkind: Namespace\nmetadata: { name: %s, labels: %s }\n' "$1" "$2" | kubectl $as apply -f -
}

kubectl delete namespace shiplog-policy-victim "$ns" --ignore-not-found --wait=true >/dev/null
kubectl create namespace shiplog-policy-victim >/dev/null
trap 'kubectl delete namespace shiplog-policy-victim "$ns" --ignore-not-found --wait=false >/dev/null' EXIT

refused 'namespace "other"' kubectl $as create namespace other
refused 'namespace with the prefix of another instance' kubectl $as create namespace "sl-x$inst-a"
refused 'quota in "default"' kubectl $as -n default create quota x --hard=pods=1
# Outside RBAC too, so refused either way; must never succeed.
if kubectl $as -n default create configmap x >/dev/null 2>&1; then echo 'FAIL: allowed: configmap in "default"'; fail=1
else echo 'ok: refused: configmap in "default"'; fi
refused 'deleting namespace "shiplog-policy-victim"' kubectl $as delete namespace shiplog-policy-victim --wait=false
refused "$ns without Pod Security restricted" apply_namespace "$ns" '{}'
allowed "$ns" apply_namespace "$ns" '{ pod-security.kubernetes.io/enforce: restricted }'
allowed "quota in $ns" kubectl $as -n "$ns" create quota q --hard=pods=1
refused "NodePort Service in $ns" kubectl $as -n "$ns" create service nodeport np --tcp=80
allowed "ClusterIP Service in $ns" kubectl $as -n "$ns" create service clusterip web --tcp=80
refused "dropping Pod Security from $ns" kubectl $as label namespace "$ns" pod-security.kubernetes.io/enforce-
allowed "deleting $ns" kubectl $as delete namespace "$ns" --wait=false

[ "$fail" = 0 ] && echo "admission policy holds" || { echo "admission policy check failed"; exit 1; }
