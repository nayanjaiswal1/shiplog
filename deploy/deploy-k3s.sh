#!/usr/bin/env bash
# Build and deploy shiplog on the k3s box. Run ON the box, from the repo root: deploy/deploy-k3s.sh
# Generated secrets are created once and never rotated by a redeploy.
# GitHub OAuth keys (required, the API won't start without them) are set separately:
#   sudo k3s kubectl -n shiplog patch secret shiplog-secrets --type=merge \
#     -p '{"stringData":{"SHIPLOG_GITHUB_CLIENT_ID":"...","SHIPLOG_GITHUB_CLIENT_SECRET":"..."}}'
#   sudo k3s kubectl -n shiplog rollout restart deploy/backend deploy/worker
# Manifests: deploy/k8s/k3s (the base in deploy/k8s/base plus Postgres and the Traefik Gateway).
set -euo pipefail
cd "$(dirname "$0")/.."
K="sudo k3s kubectl"
NS=shiplog
DOMAIN=shiplog.sadhaklab.in
# Read-only deploy key for the private kit repo (backend and frontend depend on it).
KIT_KEY=${KIT_KEY:-$HOME/.ssh/kit_deploy_key}

docker build --ssh default="$KIT_KEY" --build-arg VERSION="$(git rev-parse --short HEAD)" -t shiplog-backend:local backend
docker build --ssh default="$KIT_KEY" -t shiplog-frontend:local frontend
for img in shiplog-backend:local shiplog-frontend:local; do
  docker save "$img" | sudo k3s ctr -n k8s.io images import --all-platforms -
done

$K apply -k deploy/k8s/k3s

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
