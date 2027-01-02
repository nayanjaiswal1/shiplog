#!/usr/bin/env bash
# Build and deploy shiplog on one k3s machine with Traefik. Run ON that machine, from the repo root:
#   SHIPLOG_DOMAIN=shiplog.example.org deploy/deploy-k3s.sh
# It needs docker, openssl and sudo for k3s. TLS is not set up here: put a proxy or tunnel that
# terminates TLS in front of Traefik's port 80.
# Generated secrets are created once and never rotated by a redeploy.
# GitHub OAuth keys (required, the API won't start without them) are set separately:
#   sudo k3s kubectl -n shiplog patch secret shiplog-secrets --type=merge \
#     -p '{"stringData":{"SHIPLOG_GITHUB_CLIENT_ID":"...","SHIPLOG_GITHUB_CLIENT_SECRET":"..."}}'
#   sudo k3s kubectl -n shiplog rollout restart deploy/backend deploy/worker
# Manifests: deploy/k8s/k3s (the base in deploy/k8s/base plus Postgres and the Traefik Gateway),
# applied through a throwaway overlay that sets your domain.
set -euo pipefail
cd "$(dirname "$0")/.."
K="sudo k3s kubectl"
NS=shiplog
DOMAIN=${SHIPLOG_DOMAIN:-}
if [ -z "$DOMAIN" ]; then
  echo "SHIPLOG_DOMAIN is required: the public host name, e.g. SHIPLOG_DOMAIN=shiplog.example.org $0" >&2
  exit 1
fi
# The domain goes into YAML and a URL: host name characters only.
if ! [[ $DOMAIN =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]]; then
  echo "SHIPLOG_DOMAIN must be a lower-case host name such as shiplog.example.org, not \"$DOMAIN\"" >&2
  exit 1
fi
# Read-only deploy key for the private kit repo (backend and frontend depend on it).
KIT_KEY=${KIT_KEY:-$HOME/.ssh/kit_deploy_key}

overlay=$(mktemp -d)
trap 'rm -rf "$overlay"' EXIT
# kustomize refuses absolute paths to a base, so point at deploy/k8s/k3s relatively.
base=$(realpath --relative-to="$overlay" deploy/k8s/k3s)
cat >"$overlay/kustomization.yaml" <<EOF
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources: [$base]
patches:
  - patch: |-
      apiVersion: v1
      kind: ConfigMap
      metadata: { name: shiplog-config, namespace: $NS }
      data: { SHIPLOG_PUBLIC_URL: https://$DOMAIN }
  - target: { kind: Gateway, name: shiplog }
    patch: |-
      - { op: replace, path: /spec/listeners/0/hostname, value: $DOMAIN }
  - target: { kind: HTTPRoute, name: shiplog }
    patch: |-
      - { op: replace, path: /spec/hostnames/0, value: $DOMAIN }
EOF

docker build --ssh default="$KIT_KEY" --build-arg VERSION="$(git rev-parse --short HEAD)" -t shiplog-backend:local backend
docker build --ssh default="$KIT_KEY" -t shiplog-frontend:local frontend
for img in shiplog-backend:local shiplog-frontend:local; do
  docker save "$img" | sudo k3s ctr -n k8s.io images import --all-platforms -
done

$K apply -k "$overlay"

if ! $K -n $NS get secret shiplog-secrets >/dev/null 2>&1; then
  pw=$(openssl rand -hex 24)
  $K -n $NS create secret generic shiplog-secrets \
    --from-literal=POSTGRES_PASSWORD="$pw" \
    --from-literal=SHIPLOG_DATABASE_URL="postgres://shiplog:$pw@postgres:5432/shiplog?sslmode=disable" \
    --from-literal=SHIPLOG_JWT_SECRET="$(openssl rand -hex 32)" \
    --from-literal=SHIPLOG_COOKIE_SECRET="$(openssl rand -hex 32)" \
    --from-literal=SHIPLOG_ENCRYPTION_KEY="$(openssl rand -hex 32)"
fi

# :local tags never change, so force new pods to pick up the freshly imported images.
$K -n $NS rollout restart deploy/backend deploy/worker deploy/frontend
$K -n $NS rollout status statefulset/postgres --timeout=180s
$K -n $NS rollout status deploy/frontend --timeout=180s
$K -n $NS rollout status deploy/chrome --timeout=300s
$K -n $NS get secret shiplog-secrets -o jsonpath='{.data.SHIPLOG_GITHUB_CLIENT_ID}' | grep -q . \
  || { echo "GitHub OAuth keys not set yet: see the header of this script"; exit 1; }
$K -n $NS rollout status deploy/backend --timeout=180s
$K -n $NS rollout status deploy/worker --timeout=180s
echo "shiplog deployed: https://$DOMAIN"
