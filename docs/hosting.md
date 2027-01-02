# Hosting shiplog

One origin serves everything: the web app at `/`, the API at `/api`, MCP at `/mcp` and its OAuth server at `/.well-known/*` and `/oauth/{token,register,revoke}` (`/oauth/authorize` is the consent page in the web app). Every external URL derives from `SHIPLOG_PUBLIC_URL`.

## What runs

| Piece | Image | Notes |
|---|---|---|
| API | `ghcr.io/nayanjaiswal1/shiplog-backend`, `serve` | One replica: live agent sessions and AI test runs live in the process. Runs migrations at start under a Postgres advisory lock. |
| Worker | same image, `worker` | GitHub sync jobs, saved-test replays, the reconcile loop. Jobs are claimed with `SKIP LOCKED`; scale freely (HPA in the manifests). |
| Web | `ghcr.io/nayanjaiswal1/shiplog-frontend` | Next.js standalone server. Stateless; scale freely. |
| Chrome | `chromedp/headless-shell` | Browser for AI test runs; a NetworkPolicy lets only the API reach it and it only reaches the public internet. |
| Postgres 17 | yours | Managed or in-cluster; the k3s overlay runs one with nightly dumps. |

CI pushes both images on every merge to `main` as `:main` and `:sha-<short>`, where `<short>` is the first 7 characters of the commit. The runner's images (`shiplog-runner`, `shiplog-toolchain`, `shiplog-agent`, [deploy/runner](../deploy/runner/README.md)) get the same two tags. Both run as non-root on a read-only root filesystem. The packages are private: give the cluster a pull secret (below) or make them public in the package settings.

Probes: `/livez` (process up) and `/readyz` (database reachable, not draining) on the API and the worker. On SIGTERM the API fails `/readyz` for 5 s, then finishes in-flight requests for up to 20 s. Logs are JSON lines on stderr (text with `SHIPLOG_DEV=1`), one `http` line per request with status, duration, client IP and request ID.

## GitHub: the setup page, or by hand

Sign-in and the GitHub App can be made for you. Set `SHIPLOG_SETUP_TOKEN` (at least 32 characters, e.g. `openssl rand -hex 32`) and leave out every `SHIPLOG_GITHUB_*` key: the API starts in **setup mode**. Nobody can sign in yet, but `/api/setup*`, the runner routes and the probes work. Open `https://<domain>/setup`, paste the token, choose your account or an organization, and **Create GitHub App**. GitHub makes one App through its [manifest flow](https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest) with the permissions and events of section 2, and it signs people in too (its client id and secret replace the OAuth app of section 1). shiplog stores it encrypted with `SHIPLOG_ENCRYPTION_KEY` in the `install_github_app` table, and the API and the worker restart into ready mode on their own within 5 seconds. Then sign in with GitHub and install the App from the workspace page.

- The App made on a personal account makes that account an install admin (it may manage install runners); for an organization's App, list admins in `SHIPLOG_INSTALL_ADMINS`.
- With an http or loopback `SHIPLOG_PUBLIC_URL` the App gets no webhook; PRs are then found by the `SHIPLOG_PR_CHECK_INTERVAL` check.
- In the App's settings, switch off "Expire user authorization tokens", else sign-ins end after 8 hours.
- `SHIPLOG_GITHUB_CLIENT_ID` set always wins: the stored App is then ignored and the setup page is closed. To start over with another App, `DELETE FROM install_github_app;` and restart.

Sections 1 and 2 are the same done by hand.

## 1. GitHub OAuth app (sign-in)

GitHub, Settings, Developer settings, OAuth Apps, New:

- Homepage URL: `https://<domain>`
- Authorization callback URL: `https://<domain>/api/auth/github/callback`

shiplog asks for `repo`, `read:user` and `read:org`.

## 2. GitHub App (optional, team workspaces and live updates)

GitHub, Settings, Developer settings, GitHub Apps, New:

- Setup URL: `https://<domain>/github/setup`, tick "Redirect on update"
- Webhook URL: `https://<domain>/api/github/webhook`, a random secret (`openssl rand -hex 32`)
- Permissions, read and write: Contents, Pull requests (tasks push branches and open PRs)
- Permissions, read-only: Issues, Actions, Checks, Metadata
- Events: Pull request, Push, Create, Delete, Release, Issues, Workflow run, Check suite, Member, Repository
- Generate a private key (.pem)

### Write access for tasks (milestone 5)

Tasks push their work as a branch and open a PR, so the App needs **Contents: write** and **Pull requests: write**. An App made before milestone 5 has them read-only: change them in the App's settings, Permissions and events. GitHub then asks every installation to accept the new permissions. Until it is accepted, pushing and opening PRs fail with:

> The shiplog GitHub App needs write access to Contents and Pull requests. An owner of the GitHub account must approve the new permissions in GitHub → Settings → Applications → shiplog.

Everything else keeps working meanwhile. Without the App, tasks cannot push at all: a user's own sign-in token is never handed out.

- Each push uses its own token for that one repo with Contents write only, valid at most one hour and revoked when the push ends. PR calls use a separate token with Pull requests only.
- shiplog never force-pushes, merges, approves or closes a PR. Branch protection on GitHub is still advised, because a token cannot be limited to one branch.
- GitHub refuses changes to `.github/workflows` from Apps without the Workflows permission. shiplog does not ask for it, so such a push fails and says which files.
- No Deployments permission yet: the preview link is in a PR comment, not a GitHub deployment.

PR previews use the **Pull request** event, already in the list above: actions `opened`, `reopened`, `synchronize`, `closed`, `labeled`, `unlabeled`, `edited`, `ready_for_review` and `converted_to_draft`. An install without a public address gets no webhooks. For it the API checks open PRs every `SHIPLOG_PR_CHECK_INTERVAL` (default `1m`) with conditional requests, which do not count against GitHub's rate limit when nothing changed.

## 3. Secrets

```sh
kubectl create namespace shiplog
kubectl -n shiplog create secret generic shiplog-secrets \
  --from-literal=SHIPLOG_DATABASE_URL='postgres://USER:PASS@HOST:5432/shiplog?sslmode=require' \
  --from-literal=SHIPLOG_JWT_SECRET="$(openssl rand -hex 32)" \
  --from-literal=SHIPLOG_COOKIE_SECRET="$(openssl rand -hex 32)" \
  --from-literal=SHIPLOG_ENCRYPTION_KEY="$(openssl rand -hex 32)" \
  --from-literal=SHIPLOG_GITHUB_CLIENT_ID=... \
  --from-literal=SHIPLOG_GITHUB_CLIENT_SECRET=... \
  --from-literal=SHIPLOG_GITHUB_APP_ID=... \
  --from-literal=SHIPLOG_GITHUB_APP_SLUG=... \
  --from-literal=SHIPLOG_GITHUB_APP_WEBHOOK_SECRET=... \
  --from-file=SHIPLOG_GITHUB_APP_PRIVATE_KEY=app.private-key.pem
# Private GHCR images: a token with read:packages.
kubectl -n shiplog create secret docker-registry ghcr --docker-server=ghcr.io --docker-username=<user> --docker-password=<token>
kubectl -n shiplog patch serviceaccount default -p '{"imagePullSecrets":[{"name":"ghcr"}]}'
```

Leave out the four `SHIPLOG_GITHUB_APP_*` keys to run without the App (they are all or none). Keep the encryption key safe: it seals stored GitHub tokens. To rotate a secret, move the old value to `SHIPLOG_JWT_SECRET_PREVIOUS` / `SHIPLOG_ENCRYPTION_KEY_PREVIOUS`.

## 4. Environment

| Variable | Where | Value |
|---|---|---|
| `SHIPLOG_PUBLIC_URL` | ConfigMap, all pods | `https://<domain>`, no path. Required once `SHIPLOG_ADDR` is not loopback; must be https unless it is a loopback URL. |
| `SHIPLOG_ADDR` | ConfigMap | `0.0.0.0:8080` |
| `SHIPLOG_TRUSTED_PROXIES` | ConfigMap | CIDRs of the ingress controller and other proxies; `X-Forwarded-For` is believed only from them. Rate limits key on the client IP, so a missing entry makes every user share the proxy's limit. The base trusts the private ranges. |
| `SHIPLOG_DATABASE_URL`, `SHIPLOG_JWT_SECRET`, `SHIPLOG_COOKIE_SECRET`, `SHIPLOG_ENCRYPTION_KEY` | Secret | required; secrets at least 32 bytes |
| `SHIPLOG_GITHUB_CLIENT_ID`, `_SECRET` | Secret | required in hosted mode, unless `SHIPLOG_SETUP_TOKEN` is set |
| `SHIPLOG_SETUP_TOKEN` | Secret, API and worker | at least 32 characters; opens the setup page while GitHub is not configured |
| `SHIPLOG_GITHUB_APP_ID`, `_SLUG`, `_PRIVATE_KEY`, `_WEBHOOK_SECRET` | Secret | optional, all four together |
| `SHIPLOG_SYNC_WORKERS`, `SHIPLOG_AGENT_WORKER` | Deployment | `0`/`0` on the API, `4`/`1` on the worker |
| `SHIPLOG_BROWSER_URL` | API | `ws://chrome:9222` for AI test runs |
| `SHIPLOG_PR_CHECK_INTERVAL` | API | How often to check open PRs for PR previews; default `1m`, at least `30s`, `0` turns it off |
| `SHIPLOG_TASK_IDLE_MINUTES` | API | Built-in idle time before a task's preview sleeps; default `30`, 5 to 1440 |
| `BACKEND_URL` | web | `http://backend:8080` (also baked into the image's rewrites) |

The rest (agent model, limits, reconcile interval) are in [`.env.example`](../.env.example). The server checks the whole environment at start and exits listing every problem.

The runner's environment is in [deploy/runner/README.md](../deploy/runner/README.md). Fast start (milestone 6) adds, all optional:

| Variable | Default | Value |
|---|---|---|
| `SHIPLOG_POOL_SIZE` | `1` | Waiting workspaces for each recently used project; `0` turns them off; at most 3 |
| `SHIPLOG_POOL_MAX` | `4` | Waiting workspaces in all; 0 to 20 |
| `SHIPLOG_IMAGE_MAX_AGE` | `168h` | Age after which a project image is rebuilt in the background; at least `1h` |
| `SHIPLOG_REPO_CACHE_MIB` | `4096` | Budget of the bare repo cache on the data volume; at least 256 |

The repo cache fetches with a read-only clone token from the GitHub App; without the App, tasks download GitHub's archive as before. Codex needs an OpenAI API key (`sk-…`) added in Settings → Coding agents; the agent image holds both CLIs.

## 5. Deploy

```sh
mkdir -p deploy/k8s/prod && cd deploy/k8s/prod
cat > kustomization.yaml <<'EOF'
resources: [../base]
patches:
  - patch: |-
      apiVersion: v1
      kind: ConfigMap
      metadata: { name: shiplog-config, namespace: shiplog }
      data: { SHIPLOG_PUBLIC_URL: https://<domain> }
  - target: { kind: Ingress, name: shiplog }
    patch: |-
      - { op: replace, path: /spec/tls/0/hosts/0, value: <domain> }
      - { op: replace, path: /spec/rules/0/host, value: <domain> }
images: # pin a commit; :main moves
  - { name: ghcr.io/nayanjaiswal1/shiplog-backend, newTag: sha-<short> }
  - { name: ghcr.io/nayanjaiswal1/shiplog-frontend, newTag: sha-<short> }
EOF
kubectl apply -k .
```

The Ingress expects cert-manager with a `letsencrypt` ClusterIssuer (or replace the TLS block with your own certificate) and sends the API's paths straight to the Go server. It must accept 25 MiB bodies for GitHub webhooks (the nginx annotation is set). For one k3s machine with Traefik, `SHIPLOG_DOMAIN=<domain> deploy/deploy-k3s.sh` (run on that machine, from the repo root) builds the images there and applies `deploy/k8s/k3s` with your domain: Postgres in-cluster and a Traefik Gateway instead of the Ingress. TLS is not set up by it: put a proxy or tunnel that terminates TLS in front of Traefik's port 80.

## Limits

Per client IP, per API process: GitHub sign-in 30/min, OAuth client registration 100/hour (plus a global 500/hour), OAuth token and revoke 600/min, webhooks 3000/min, setup page App creation 10/min. Over the limit is `429` with `Retry-After`. Request bodies: 1 MiB for the JSON API, 25 MiB for webhooks.

## Connect an MCP client

`https://<domain>/mcp`. Remote clients (claude.ai, ChatGPT) discover the OAuth server and register themselves; local ones can use a personal token from Settings, MCP access.
