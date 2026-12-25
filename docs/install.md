# Install shiplog on your machine

One command runs all of shiplog in Docker on one machine: Postgres, the API, the worker, the web
app, and a small Kubernetes (k3s) where the runner starts your previews and coding agents. It
listens on `127.0.0.1` only. To run shiplog on a server or your own cluster instead, see
[hosting.md](hosting.md) and [deploy/runner](../deploy/runner/README.md).

## Requirements

- Linux, macOS or Windows (WSL 2) with Docker Engine or Docker Desktop, and Docker Compose 2.20 or
  later (`docker compose version`).
- At least 6 GiB of memory for Docker (Docker Desktop: Settings, Resources). The installer
  refuses less. Previews get 60 % of it minus 3 GiB for shiplog itself, and at least 2 GiB.
  One task gets 4 GiB by default, or all of that when it is less (2 GiB on a 6 GiB Docker,
  so one task at a time; each task beyond the first needs about 7 GiB more for Docker).
- `bash` and `curl`.
- Free ports on `127.0.0.1`: 3000 (dashboard), 8090 (preview links), 6443 (the cluster's API).
- The images. By default the installer pulls `ghcr.io/nayanjaiswal1/shiplog-*:main`; this needs
  the packages to be readable by you (`docker login ghcr.io` while they are private). With
  `--build` it builds them from your checkout instead, which needs read access to the private
  `github.com/nayanjaiswal1/kit` through an SSH key or agent (`SHIPLOG_BUILD_SSH`, default
  `$SSH_AUTH_SOCK`).
- A GitHub account, and a Claude or OpenAI API key for coding agents.

## One command

```sh
git clone <this repository> shiplog && cd shiplog
deploy/local/install.sh
```

| Flag | Meaning |
|---|---|
| `--build` | build the five images from this checkout as `…:local` instead of pulling them |
| `--version <tag>` | run another image tag: `main` (default) or `sha-<short>` |
| `--yes` | ask nothing (the first run asks once before starting a privileged container) |
| `--reset-runner` | give the local runner a new token (the old one stops working at once) |

The installer:

1. checks Docker, Compose and Docker's memory;
2. writes `deploy/local/.env` once (mode 600): a Postgres password, the JWT, cookie and
   encryption secrets and the setup token, each 32 random bytes. It never overwrites them;
   `--version` and the port variables `SHIPLOG_PORT`, `SHIPLOG_PREVIEW_PORT` and
   `SHIPLOG_KUBE_PORT` (set them in your shell) change only those lines;
3. pulls or builds the images and starts the containers (`docker compose up --wait`);
4. loads the runner, toolchain and agent images into k3s;
5. writes `deploy/local/kubeconfig` (mode 600) for `kubectl` against the local cluster;
6. creates the runner `local` in shiplog (once), and installs it in k3s with its settings;
7. prints the next link.

Running it again is safe: it keeps your secrets, data and runner, and restarts the runner only
when its settings changed.

## First run

1. Open the link the installer prints, `http://localhost:3000/setup#token=…`. The token is the
   setup token from `.env`; after `#` it stays in your browser and is never sent in a request
   line or logged. Lost it? `grep SHIPLOG_SETUP_TOKEN deploy/local/.env`.
2. Choose **Your account** or **An organization** (its login), then **Create GitHub App**.
   GitHub shows the App it will make for your install; confirm. shiplog stores the App's keys
   encrypted and restarts itself in a few seconds.
3. In the App's settings on GitHub (your Settings, or the organization's, then Developer
   settings, GitHub Apps, the new App), General, turn off **Expire user authorization tokens**. Otherwise you are signed out every 8 hours.
4. **Sign in with GitHub**, then install the App on the repositories you want previews of (the
   dashboard offers the install link).
5. Settings, Coding agents: add a Claude or OpenAI API key.
6. **Get started** shows what is still missing: the App, its installation, an online runner,
   network isolation in the runner's cluster, enough memory, and a key.
7. On a project's **Preview settings** page, **Draft it for me** writes a `.shiplog/preview.yml` from your
   repository's files. Nothing runs until that file is in the repository and approved.

Next: [your first task](first-task.md), from that config to a preview and a pull request, screen
by screen.

Without a public HTTPS address the App has no webhook: shiplog finds new pull requests with a
check every minute.

## Preview links

Previews open at `http://<name>.preview.localhost:8090`. Browsers send every `*.localhost` name
to your own machine, so no DNS is needed. Links are plain HTTP and reach only this machine.

## Upgrade

Back up first:

```sh
docker compose -f deploy/local/compose.yaml exec -T postgres pg_dump -U shiplog shiplog > shiplog-backup.sql
```

Then run the installer with the new tag (or `git pull` and `--build`):

```sh
deploy/local/install.sh --version sha-<short>
```

Database migrations run when the API starts. The runner is replaced with `Recreate` (one pod at
a time, a few seconds without a runner); running previews keep running meanwhile.

## Uninstall

```sh
deploy/local/uninstall.sh            # stop everything; data and cluster are kept
deploy/local/uninstall.sh --purge    # also delete the data, the cluster and kubeconfig
```

`--purge` deletes the Postgres and k3s volumes (every preview with them), and asks before it
deletes `deploy/local/.env` (`--yes` deletes it without asking). The images stay; remove them
with:

```sh
docker image rm $(docker image ls -q 'ghcr.io/nayanjaiswal1/shiplog-*') postgres:17.7-bookworm rancher/k3s:v1.34.13-k3s1
```

## Start over with another GitHub App

The App made on the setup page is never replaced by the dashboard. To make a new one, delete the
stored one and restart the API and worker; shiplog is then back in setup mode:

```sh
docker compose -f deploy/local/compose.yaml exec -T postgres psql -U shiplog -d shiplog -c 'DELETE FROM install_github_app'
docker compose -f deploy/local/compose.yaml restart backend worker
```

Delete the old App on GitHub too (its settings, Advanced, Delete).

## Troubleshooting

- **"Docker has N MiB of memory"**: raise Docker Desktop's memory (Settings, Resources) to 6 GiB
  or more and apply.
- **A port is in use** (`bind: address already in use`): pick others, for example
  `SHIPLOG_PORT=3100 SHIPLOG_PREVIEW_PORT=8190 SHIPLOG_KUBE_PORT=6543 deploy/local/install.sh`.
  They are kept in `.env` for later runs.
- **Preview links do not open**: `*.localhost` must resolve to `127.0.0.1`. Chrome, Edge,
  Firefox and recent `curl` do this themselves; Safari and some other tools ask the system
  resolver, which may not. Use another browser, or add the preview's name to your hosts file.
- **The runner is not online**: `KUBECONFIG=deploy/local/kubeconfig kubectl -n shiplog-runner logs deploy/shiplog-runner`.
  If its token was refused (the runner was deleted in the dashboard), run
  `deploy/local/install.sh --reset-runner`.
- **The isolation check fails**: k3s did not enforce NetworkPolicy; the runner's log says why,
  and the runner takes no task until the check passes.
- **Something else**: `docker compose -f deploy/local/compose.yaml logs backend worker web k3s`.

## What the k3s container may do

k3s runs Kubernetes inside a Docker container, and Kubernetes needs to manage cgroups, network
namespaces and mounts for its pods. So the container is **privileged**: it can do anything root
can do on the machine (or, with Docker Desktop, in Docker's virtual machine). This is the same
as kind, k3d and minikube's Docker driver.

What protects you is what runs inside it: the runner starts previews and coding agents as
restricted pods (non-root, no added capabilities, Pod Security `restricted`), each in its own
namespace whose network rules block private addresses, so a preview cannot reach your home
network, the shiplog API or the other containers; the runner checks this before it takes any
task. Model keys and GitHub tokens never enter a preview's containers
([security](tasks/security.md)). The cluster's API listens on `127.0.0.1:6443` only, and
`deploy/local/kubeconfig` is its admin login: keep it to yourself.
