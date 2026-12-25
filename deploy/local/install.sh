#!/usr/bin/env bash
# One-command local install of shiplog: Postgres, the API, the worker, the web app and k3s with
# the runner, all in Docker on 127.0.0.1 (docs/install.md). Safe to run again: it keeps .env,
# the data and the runner, and resumes or upgrades what is there.
set -euo pipefail
shopt -s lastpipe # `kubectl apply … | applied` sets changed in this shell

usage() {
  cat <<'EOF'
Usage: deploy/local/install.sh [--build] [--version <tag>] [--yes] [--reset-runner]

  --build           build the five images from this checkout as <prefix>-*:local
                    (needs SHIPLOG_BUILD_SSH, default $SSH_AUTH_SOCK: a key or agent
                    with read access to github.com/nayanjaiswal1/kit)
  --version <tag>   image tag to run: main (default), sha-<short>, or local
  --yes             ask nothing
  --reset-runner    give the local runner a new token
  -h                this help

SHIPLOG_PORT, SHIPLOG_PREVIEW_PORT and SHIPLOG_KUBE_PORT, when set, replace the ports in
deploy/local/.env (defaults 3000, 8090, 6443).
EOF
}

die() { echo "install: $*" >&2; exit 1; }
step() { echo "==> $*"; }

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../.." && pwd)
env_file="$here/.env"
kubeconfig="$here/kubeconfig"

build=0 yes=0 reset_runner=0 version=""
while [ $# -gt 0 ]; do
  case "$1" in
    --build) build=1 ;;
    --version)
      [ $# -ge 2 ] || die "--version needs a tag"
      version=$2
      shift
      ;;
    --yes) yes=1 ;;
    --reset-runner) reset_runner=1 ;;
    -h) usage; exit 0 ;;
    *) usage >&2; die "unknown argument: $1" ;;
  esac
  shift
done
if [ "$build" = 1 ]; then
  [ -z "$version" ] || [ "$version" = local ] || die "--build makes the tag local; leave out --version"
  version=local
fi
if [ -n "$version" ] && ! [[ "$version" =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]]; then
  die "--version: $version is not an image tag"
fi

compose() { docker compose --project-directory "$here" -f "$here/compose.yaml" --env-file "$env_file" "$@"; }
kc() { compose exec -T k3s kubectl "$@"; }

# --- 1. Docker -------------------------------------------------------------------------------
step "Checking Docker"
command -v docker >/dev/null || die "Docker is not installed (docs/install.md, Requirements)"
command -v curl >/dev/null || die "curl is not installed"
docker info >/dev/null 2>&1 || die "Docker is not running, or this user may not use it"
cv=$(docker compose version --short 2>/dev/null) || die "docker compose is missing; install Docker Compose 2.20 or later"
cv=${cv#v}
IFS=. read -r cv_major cv_minor _ <<<"$cv"
if ! [[ "$cv_major" =~ ^[0-9]+$ && "${cv_minor%%[!0-9]*}" =~ ^[0-9]+$ ]] ||
  [ "$cv_major" -lt 2 ] || { [ "$cv_major" -eq 2 ] && [ "${cv_minor%%[!0-9]*}" -lt 20 ]; }; then
  die "docker compose $cv is too old; 2.20 or later is needed"
fi
mem_bytes=$(docker info --format '{{.MemTotal}}')
[[ "$mem_bytes" =~ ^[0-9]+$ ]] || die "cannot read Docker's memory from docker info"
mem_mib=$((mem_bytes / 1024 / 1024))
if [ "$mem_mib" -lt 6144 ]; then
  die "Docker has $mem_mib MiB of memory; shiplog needs at least 6 GiB (Docker Desktop: Settings, Resources)"
fi

# --- 2. deploy/local/.env --------------------------------------------------------------------
env_get() { # key: its last value in .env, or ""
  sed -n "s/^$1=//p" "$env_file" | tail -n 1
}
env_set() { # key value: replace or add, only when it differs (so a re-run leaves .env as is)
  local cur tmp
  if grep -q "^$1=" "$env_file"; then
    cur=$(env_get "$1")
    [ "$cur" = "$2" ] && return 0
    tmp=$(mktemp "$here/.env.XXXXXX")
    awk -v k="$1" -v v="$2" 'index($0, k "=") == 1 { print k "=" v; next } { print }' "$env_file" >"$tmp"
    chmod 600 "$tmp"
    mv "$tmp" "$env_file"
  else
    printf '%s=%s\n' "$1" "$2" >>"$env_file"
  fi
}
env_default() { # key value: add when missing
  grep -q "^$1=" "$env_file" || printf '%s=%s\n' "$1" "$2" >>"$env_file"
}
random_hex() { # 32 random bytes as hex
  od -An -tx1 -N32 /dev/urandom | tr -d ' \n'
}

step "Settings in $env_file"
if [ ! -f "$env_file" ]; then
  if [ "$yes" != 1 ]; then
    [ -t 0 ] || die "first install: run it in a terminal, or pass --yes"
    cat <<'EOF'
This installs shiplog in Docker on this machine. The runner's cluster (k3s) runs in a
privileged container, as every Kubernetes in Docker does: it can act as root on this machine.
Everything listens on 127.0.0.1 only. docs/install.md explains what runs and why.
EOF
    read -r -p "Continue? [y/N] " answer
    [[ "$answer" =~ ^[Yy] ]] || die "stopped; nothing was changed"
  fi
  (umask 077 && : >"$env_file")
fi
chmod 600 "$env_file"
for key in POSTGRES_PASSWORD SHIPLOG_JWT_SECRET SHIPLOG_COOKIE_SECRET SHIPLOG_ENCRYPTION_KEY SHIPLOG_SETUP_TOKEN; do
  if [ -z "$(env_get "$key")" ]; then
    grep -q "^$key=" "$env_file" && die "$key is empty in $env_file; remove the line to generate it"
    env_default "$key" "$(random_hex)"
  fi
done
env_default SHIPLOG_VERSION main
env_default SHIPLOG_IMAGE_PREFIX ghcr.io/nayanjaiswal1/shiplog
env_default SHIPLOG_PORT 3000
env_default SHIPLOG_PREVIEW_PORT 8090
env_default SHIPLOG_KUBE_PORT 6443
env_default SHIPLOG_SUBNET 172.30.77.0/24
env_default SHIPLOG_API_IP 172.30.77.10
[ -z "$version" ] || env_set SHIPLOG_VERSION "$version"
# 60 % of Docker's memory for tasks, less 3 GiB for shiplog and k3s themselves. A task's
# default memory (API) and the most one task may hold (runner) are capped by it, else on a
# small Docker no task would ever fit the runner.
max_memory=$((mem_mib * 60 / 100 - 3072))
[ "$max_memory" -ge 2048 ] || max_memory=2048
task_memory=$((max_memory < 4096 ? max_memory : 4096))
env_set SHIPLOG_TASK_DEFAULT_MEMORY_MIB "$task_memory"
for key in SHIPLOG_PORT SHIPLOG_PREVIEW_PORT SHIPLOG_KUBE_PORT; do
  value=${!key:-}
  [ -z "$value" ] || env_set "$key" "$value"
done

version=$(env_get SHIPLOG_VERSION)
prefix=$(env_get SHIPLOG_IMAGE_PREFIX)
port=$(env_get SHIPLOG_PORT)
preview_port=$(env_get SHIPLOG_PREVIEW_PORT)
kube_port=$(env_get SHIPLOG_KUBE_PORT)
api_ip=$(env_get SHIPLOG_API_IP)
for p in "$port" "$preview_port" "$kube_port"; do
  if ! [[ "$p" =~ ^[0-9]{1,5}$ ]] || [ "$p" -lt 1 ] || [ "$p" -gt 65535 ]; then
    die "$p in $env_file is not a port"
  fi
done
[[ "$version" =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]] || die "SHIPLOG_VERSION in $env_file is not an image tag"
[[ "$prefix" =~ ^[a-z0-9][a-z0-9._/:-]*$ ]] || die "SHIPLOG_IMAGE_PREFIX in $env_file is not an image name"
[[ "$api_ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "SHIPLOG_API_IP in $env_file is not an IPv4 address"

# --- 3. Images and containers ----------------------------------------------------------------
img() { echo "$prefix-$1:$version"; }
if [ "$build" = 1 ]; then
  ssh_src=${SHIPLOG_BUILD_SSH:-${SSH_AUTH_SOCK:-}}
  [ -n "$ssh_src" ] || die "--build needs SHIPLOG_BUILD_SSH or SSH_AUTH_SOCK: a key file or agent with read access to github.com/nayanjaiswal1/kit"
  step "Building the images as $(img '*')"
  export DOCKER_BUILDKIT=1
  docker build --ssh "default=$ssh_src" --build-arg VERSION=local -t "$(img backend)" "$root/backend"
  docker build --ssh "default=$ssh_src" --build-arg VERSION=local --target runner -t "$(img runner)" "$root/backend"
  docker build --ssh "default=$ssh_src" -t "$(img frontend)" "$root/frontend"
  docker build -t "$(img toolchain)" "$root/deploy/toolchain"
  docker build --build-arg BASE="$(img toolchain)" -t "$(img agent)" "$root/deploy/agent"
elif [ "$version" = local ]; then
  step "Using the images built before ($(img '*'))"
  for c in backend frontend runner toolchain agent; do
    docker image inspect "$(img "$c")" >/dev/null 2>&1 || die "$(img "$c") is missing; run install.sh --build"
  done
else
  step "Pulling the images at $version"
  compose pull
  for c in runner toolchain agent; do docker pull "$(img "$c")"; done
fi

step "Starting the containers"
compose up -d --wait

# --- 4. k3s and its images -------------------------------------------------------------------
step "Waiting for the k3s node"
for _ in $(seq 60); do
  [ -n "$(kc get nodes -o name 2>/dev/null)" ] && break
  sleep 3
done
kc wait --for=condition=Ready node --all --timeout=180s >/dev/null

step "Loading the runner, toolchain and agent images into k3s"
for c in runner toolchain agent; do
  want=$(docker image inspect -f '{{.Id}}' "$(img "$c")")
  have=$(compose exec -T k3s crictl inspecti -o go-template --template '{{.status.id}}' "$(img "$c")" 2>/dev/null || true)
  if [ "$have" = "$want" ]; then
    echo "$(img "$c") is up to date"
    continue
  fi
  docker save "$(img "$c")" | compose exec -T k3s ctr -n k8s.io images import -
done

# --- 5. kubeconfig ---------------------------------------------------------------------------
step "Writing $kubeconfig"
tmp=$(mktemp "$here/.kubeconfig.XXXXXX")
chmod 600 "$tmp"
compose exec -T k3s cat /etc/rancher/k3s/k3s.yaml |
  sed "s#https://127\.0\.0\.1:6443#https://127.0.0.1:$kube_port#" >"$tmp"
grep -q "https://127.0.0.1:$kube_port" "$tmp" || { rm -f "$tmp"; die "k3s wrote an unexpected kubeconfig"; }
mv "$tmp" "$kubeconfig"

# --- 6. The runner ---------------------------------------------------------------------------
changed=0
applied() { # reads kubectl apply output; any line not "unchanged" is a change
  local out
  out=$(cat)
  [ -n "$out" ] || return 0
  echo "$out"
  if grep -qv ' unchanged$' <<<"$out"; then changed=1; fi
}

step "The runner"
kc apply -f /shiplog/deploy/runner/namespace.yaml | applied
if [ "$reset_runner" = 1 ] || ! kc -n shiplog-runner get secret shiplog-runner >/dev/null 2>&1; then
  echo "Creating the local runner in shiplog"
  out=$(compose exec -T backend /shiplog local-runner local)
  token=$(sed -n 's/.*"token":"\([^"]*\)".*/\1/p' <<<"$out")
  instance=$(sed -n 's/.*"instance":"\([^"]*\)".*/\1/p' <<<"$out")
  [[ "$token" =~ ^slr_[A-Za-z0-9_-]+$ ]] || die "shiplog local-runner printed no runner token"
  [[ "$instance" =~ ^[a-z0-9]{1,8}$ ]] || die "shiplog local-runner printed no runner instance"
  # The token goes through stdin, never a command line.
  printf '%s' "$token" |
    kc -n shiplog-runner create secret generic shiplog-runner \
      --from-file=SHIPLOG_RUNNER_TOKEN=/dev/stdin --dry-run=client -o yaml |
    kc apply -f - | applied
  kc -n shiplog-runner create configmap shiplog-runner-instance \
    --from-literal=instance="$instance" --dry-run=client -o yaml |
    kc apply -f - | applied
  unset token out
fi

kc -n shiplog-runner create configmap shiplog-runner \
  --from-literal=SHIPLOG_URL="http://$api_ip:8080" \
  --from-literal=SHIPLOG_PREVIEW_URL="http://{host}.preview.localhost:$preview_port" \
  --from-literal=SHIPLOG_DEFAULT_IMAGE="$(img toolchain)" \
  --from-literal=SHIPLOG_AGENT_IMAGE="$(img agent)" \
  --from-literal=SHIPLOG_DATA_NAMESPACE= \
  --from-literal=SHIPLOG_MAX_TASKS=3 \
  --from-literal=SHIPLOG_MAX_MEMORY_MIB="$max_memory" \
  --from-literal=SHIPLOG_TASK_MEMORY_MIB="$task_memory" \
  --dry-run=client -o yaml |
  kc apply -f - | applied

# The overlay names ghcr.io/nayanjaiswal1/shiplog-runner:main; swap in this install's image.
default_runner=ghcr.io/nayanjaiswal1/shiplog-runner:main
manifests=$(kc kustomize /shiplog/deploy/local/runner)
grep -q "image: $default_runner\$" <<<"$manifests" || die "deploy/local/runner does not name $default_runner"
manifests=${manifests//"image: $default_runner"/"image: $(img runner)"}
deploy_before=$(kc -n shiplog-runner get deploy shiplog-runner -o jsonpath='{.metadata.generation}' 2>/dev/null || true)
kc apply -f - <<<"$manifests" | applied
deploy_after=$(kc -n shiplog-runner get deploy shiplog-runner -o jsonpath='{.metadata.generation}')
# A new Deployment or template rolls out by itself; a changed Secret or ConfigMap needs a restart.
if [ "$changed" = 1 ] && [ "$deploy_before" = "$deploy_after" ]; then
  kc -n shiplog-runner rollout restart deploy/shiplog-runner
fi
kc -n shiplog-runner rollout status deploy/shiplog-runner --timeout=180s

# --- 7. Next step ----------------------------------------------------------------------------
echo
mode=$(curl -fsS "http://127.0.0.1:$port/api/setup" 2>/dev/null || true)
if grep -q '"mode":"setup"' <<<"$mode"; then
  echo "shiplog runs. Open this link to create its GitHub App (the token after # stays in your browser):"
  echo
  echo "  http://localhost:$port/setup#token=$(env_get SHIPLOG_SETUP_TOKEN)"
else
  echo "shiplog runs: http://localhost:$port"
fi
echo
echo "kubectl for the runner's cluster: KUBECONFIG=$kubeconfig kubectl get pods -A"
