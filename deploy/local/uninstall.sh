#!/usr/bin/env bash
# Stops the local install (deploy/local/install.sh). Data and the cluster are kept, so
# install.sh resumes; --purge removes them too (docs/install.md, Uninstall).
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: deploy/local/uninstall.sh [--purge] [--yes]

  --purge   also remove the data: the Postgres and k3s volumes (every preview with them),
            deploy/local/kubeconfig and, after a question or with --yes, deploy/local/.env
  --yes     ask nothing
  -h        this help

Images are kept; docs/install.md shows how to remove them.
EOF
}

die() { echo "uninstall: $*" >&2; exit 1; }

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
env_file="$here/.env"

purge=0 yes=0
while [ $# -gt 0 ]; do
  case "$1" in
    --purge) purge=1 ;;
    --yes) yes=1 ;;
    -h) usage; exit 0 ;;
    *) usage >&2; die "unknown argument: $1" ;;
  esac
  shift
done

command -v docker >/dev/null || die "Docker is not installed"
args=(--project-directory "$here" -f "$here/compose.yaml")
# Without .env (already removed) compose still finds the project's containers by name.
[ ! -f "$env_file" ] || args+=(--env-file "$env_file")

if [ "$purge" = 1 ]; then
  echo "==> Removing the containers, the network and the volumes of shiplog"
  docker compose "${args[@]}" down -v --remove-orphans
  rm -f "$here/kubeconfig"
  if [ -f "$env_file" ]; then
    answer=n
    if [ "$yes" = 1 ]; then
      answer=y
    elif [ -t 0 ]; then
      read -r -p "Remove $env_file (the secrets; a new install makes new ones)? [y/N] " answer
    fi
    if [[ "$answer" =~ ^[Yy] ]]; then
      rm -f "$env_file"
      echo "Removed $env_file"
    else
      echo "Kept $env_file"
    fi
  fi
else
  echo "==> Stopping shiplog (data and cluster kept; deploy/local/install.sh starts it again)"
  docker compose "${args[@]}" down --remove-orphans
fi
