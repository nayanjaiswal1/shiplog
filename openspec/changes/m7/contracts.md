# Milestone 7 contract: one-command install

Status: binding for the pieces of milestone 7. Change this file first, in the same PR, and say why. Sources: [roadmap §7](../../../docs/tasks/roadmap.md#7-one-command-install), [design §2, §8, §17](../../../docs/tasks/design.md), [spec §6.1, §6.2](../../../docs/tasks/spec.md#6-user-journey), [security §4, §5, §7](../../../docs/tasks/security.md), [config](../../../docs/tasks/config.md), [open-source checklist](../../../docs/open-source.md), milestones [1a](../run-project-preview/contracts.md) to [6](../m6/contracts.md).

Written and committed with this file (the pieces must not change them without changing this file):

| File | What |
|---|---|
| `backend/internal/store/migrations/017_tasks_m7.sql` | All schema of the milestone (§2) |
| `backend/internal/runnerapi/m7.go` (+ `m7_test.go`); `PollRequest.Checks` (`protocol.go`) | Runner protocol (§5) |
| `backend/internal/setup/types.go` | Setup API JSON shapes and constants (§3.1, §3.2, §3.5, §4) |
| `backend/internal/tasks/m7.go` | Draft API JSON shapes and limits (§3.3, §4) |
| `backend/internal/coding/complete.go` | `coding.Completer`, the one-shot model call of drafts (§3.3) |
| `tasks.Options.GitHubWebURL` (`tasks.go`), set in `cmd/shiplog/app.go` | github.com origin for the draft's "new file" link |

## 1. Owner decisions applied (2026-12-23, unchanged here)

- Postgres for `deploy/data` is 17, pinned to `postgres:17.7-bookworm`. The local install's own Postgres uses the same exact tag.
- MinIO stays, pinned to `RELEASE.2025-04-22T22-12-26Z` (last community image), cluster-internal behind its NetworkPolicy, with the `ponytail:` upgrade note in `deploy/data/minio.yaml` (already there; nothing to change). The local install runs no shared MinIO (§7.1).
- Toolchain image `ghcr.io/nayanjaiswal1/shiplog-toolchain`, tags `:main` and `:sha-<short>`, built by CI on main (already in `ci.yml`).
- kit stays private: CI reads it with `KIT_DEPLOY_KEY`; MindForge previews through the `KIT_READ_TOKEN` project secret. So `install.sh --build` needs read access to kit (§7.2), and pulling images needs the GHCR packages to be readable (open decision §12).
- Licence Apache-2.0 (`LICENSE`), no per-file headers (the docs require none). New files get no header.
- Nothing is published, pushed, made public, and no GitHub or repo setting is changed by this milestone's build. No piece runs `docker`, `kubectl`, `ssh` or a GitHub API write on any machine: scripts are checked with `shellcheck` and run only by the CI job of §7.5.

## 2. Schema (`017_tasks_m7.sql`, the only migration)

- `install_github_app`: at most one row (`id BOOLEAN PRIMARY KEY DEFAULT true CHECK (id)`). `app_id`, `slug`, `html_url`, `owner_login`, `owner_id`, `owner_type` (`User`|`Organization`), `client_id`, and the encrypted (`secrets.Vault`, base64, like `agent_keys.value_enc`) `client_secret_enc`, `private_key_enc`, `webhook_secret_enc`; `created_at`. Written once by the setup callback (`INSERT … ON CONFLICT DO NOTHING`; 0 rows → "exists"), never updated by the API. Removing it is a documented manual step (`docs/install.md`, "Start over with another GitHub App").
- `preview_config_drafts`: primary key `(project_id, repo)`; `ref`, `commit_sha` (40 hex), `body` (≤ 65536), `agent` (`claude`|`codex`), `model`, `key_id` (`ON DELETE SET NULL`), `created_by`, `created_at`. A new draft replaces the row (`INSERT … ON CONFLICT (project_id, repo) DO UPDATE`). Deleted with the project.
- `agent_usage.task_id` drops `NOT NULL`: `NULL` is a config draft. The existing `UNIQUE NULLS NOT DISTINCT (key_id, task_id, user_id, model, day)` stays and is the `ON CONFLICT` target of draft usage. Drafts count toward `max_day_tokens` (the `usedToday` query already sums by key and day) and never toward `max_task_tokens`.
- `runners.checks JSONB NOT NULL DEFAULT '{}'` (object, ≤ 8 KiB): the runner's last `runnerapi.Checks`, replaced on every poll. `'{}'` scans as zero `Checks` (statuses `""`).

## 3. Flows

### 3.1 Setup mode (API piece)

- New env `SHIPLOG_SETUP_TOKEN` (§6). `config.Load` no longer fails without `SHIPLOG_GITHUB_CLIENT_ID` when `SHIPLOG_SETUP_TOKEN` is set (or `SHIPLOG_DEV=1` as today); a set token shorter than `setup.MinTokenLen` (32) is a config error.
- GitHub source, decided once in `newApp` after migrations: `SHIPLOG_GITHUB_CLIENT_ID` set → `env` (the stored App is ignored, and setup is closed). Else a row in `install_github_app` → `stored`: `newApp` decrypts it and fills `cfg.GitHubClientID`, `GitHubClientSecret`, `GitHubAppID`, `GitHubAppSlug`, `GitHubAppPrivateKey`, `GitHubAppWebhookSecret` before anything reads them, so OAuth sign-in (with the App's own client id and secret), installation tokens, webhooks and `workspaces.AppInfo` work exactly as with the env vars. Else `missing`.
- **Setup mode** = `missing` and not `DevLoginEnabled()`. The app is built as today with OAuth and the App off: nobody can sign in, so every signed-in route answers 401 as usual; the runner routes (`/api/runner/*`), health and `/api/setup*` work. This lets the local runner poll and run its isolation check before GitHub exists (§7.5 relies on it).
- **Restart into ready mode, in process.** Both `shiplog serve` and `shiplog worker` started in setup mode check `SELECT EXISTS (SELECT 1 FROM install_github_app)` every 5 s; the API's callback also signals at once. On a row, the process shuts its HTTP server down gracefully (no 5 s drain), closes the app and runs `newApp` again, now `stored`. `run` in `cmd/shiplog/main.go` becomes that loop. No container restart policy is relied on. `ponytail:` comment: a 5 s poll per process; a `LISTEN/NOTIFY` would make it instant.
- `GET /api/setup` is public in every mode and returns `setup.Status` (no secret ever).

### 3.2 GitHub App manifest flow (API piece)

1. `POST /api/setup/github/manifest` `{token, org}` (public, JSON, rate limit 10/min per client IP with `internal/ratelimit`). Setup mode only, else 409 `{"error":"setup_closed"}`. Wrong token: 403 `{"error":"bad_token"}` (constant-time compare). `org` `""` or a GitHub login (`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`, else 422 field `org`).
2. The answer sets `StateCookie` (32 random bytes hex; HttpOnly, SameSite=Lax, `Path=/api/setup`, Max-Age 3600, Secure when `cfg.SecureCookies()`) and returns `ManifestResponse`: `post_url` = `<GitHubWebURL>/settings/apps/new?state=<state>`, or `<GitHubWebURL>/organizations/<org>/settings/apps/new?state=<state>`; `manifest`:
   - `name` `shiplog-` + 6 random lower-case letters and digits; `url` = PublicURL; `public` false.
   - `redirect_url` = PublicURL + `/api/setup/github/callback`; `callback_urls` = [PublicURL + `/api/auth/github/callback`]; `setup_url` = PublicURL + `/github/setup` with `setup_on_update` true (the existing installation route).
   - `default_permissions`: `contents: write`, `pull_requests: write`, `metadata: read`, `issues: read`, `actions: read`, `checks: read`, `members: read` (docs/hosting.md's list; `members` stands in for the OAuth app's `read:org`).
   - `Status.Webhooks` = PublicURL is https and not loopback. `hook_attributes` is always sent as {url: PublicURL + `/api/github/webhook`, active: `Status.Webhooks`}, because GitHub defaults `active` to true and then requires a URL. When `Status.Webhooks`, `default_events` = `pull_request, push, create, delete, release, issues, workflow_run, check_suite, member, repository`. Otherwise `active: false` and `default_events: []`; PRs are found by the one-minute check (`SHIPLOG_PR_CHECK_INTERVAL`).
3. The page POSTs an HTML form with the single field `manifest` (the JSON) to `post_url`; GitHub creates the App and redirects to `redirect_url?code=…&state=…`.
4. `GET /api/setup/github/callback`: the `state` query must equal the cookie (constant time); the cookie is cleared either way. Then `POST <GitHubAPIURL>/app-manifests/{code}/conversions` (no auth, 15 s timeout), which answers `id, slug, html_url, owner{login,id,type}, client_id, client_secret, webhook_secret (null without a webhook), pem`. A null `webhook_secret` is replaced by 32 random bytes hex. The row is inserted in one statement; then the restart of §3.1 is signalled. Answers are always a 303 to the dashboard: `/setup?done=1`, or `/setup?error=state|conversion|exists|closed`. The code, the pem and the secrets are never logged (on a network error only the cause, since the URL holds the code). As built, the order is: state, setup mode (`closed`), the code's format (1..200 of `[A-Za-z0-9_-]`, else `conversion` without calling GitHub), the conversion, the insert. In setup mode without `SHIPLOG_SETUP_TOKEN` the manifest call answers 409 `setup_closed` (`setup_open: false`).
5. After the restart `/setup?done=1` polls `GET /api/setup` until `mode = ready`, then offers **Sign in with GitHub**; after sign-in the existing workspace flow installs the App (`AppInfo` install link).

### 3.3 Draft it for me (draft piece; spec §6.2 step 2)

`POST /api/projects/{slug}/preview-config/draft` with `tasks.DraftRequest`; any member of the workspace who can see the project. Nothing from the repo runs: the API reads files through GitHub and asks the model once or twice.

1. Validate (422 fields): `repo` is one of the project's repos; `key_id` is a key the caller may use (`chooseKey` rules: their personal key or a workspace key, not paused, allowed for the project); `model` matches the model pattern and, when the key lists models, is one of them. `model ""` = the key's first listed model, else for `claude` `claude-opus-5-5` (`draftDefaultClaude` in `draft.go`: the `qa` constant is unexported), else (codex without a list) 422 `model` "Name a model for this Codex key.". Paused key → 409 `key_paused`; the key's day tokens used ≥ `max_day_tokens` → 409 `key_limit`. Rate limit 10 drafts per hour per user (429).
2. Read the repo with `workspaces.Service.GitHub(ctx, workspaceID, userID)`: ref = `ref` or the repo's default branch; commit = `RefCommit`; tree = `GET /repos/{repo}/git/trees/{commit}?recursive=1` (a new `github.Client.Tree` in `backend/internal/github/trees.go`), first `DraftMaxTree` blob paths. Quote, up to `DraftMaxFiles` bytes total, at most 40 files, shallowest first, the files at depth ≤ 2 (at most two folders deep; a file over 16 KiB, by the tree's size, is skipped, not cut) named: `README*`, `package.json`, `go.mod`, `Makefile`, `Procfile`, `Dockerfile*`, `docker-compose*.y*ml`, `compose*.y*ml`, `.env.example`, `.env.sample`, `pyproject.toml`, `requirements*.txt`, `Gemfile`, `Cargo.toml`, `pom.xml`, `build.gradle*`, `.air.toml`, `vite.config.*`, `next.config.*`, `manage.py`, `prisma/schema.prisma`, plus an existing `.shiplog/preview.yml`. Never `.env` or any other file.
3. System prompt: an embedded reference of the preview.yml format (`backend/internal/tasks/draft_prompt.md`, `go:embed`; condensed from `docs/tasks/config.md`, with a comment at its top to keep both in step) and the rules: answer with the YAML only, no secret values (name them under `${secrets.*}`), use `${random.*}` for development secrets, `${postgres.*}` etc. for data.
4. Call `coding.Completer` of the key's agent (`claude` and `codex` both implement it, §3.3.1) with `MaxTokens = DraftMaxOutput`, inside `DraftTimeout`. Strip one surrounding ```` ``` ```` fence. `config.Parse` it; on an error, one more call with the errors appended; still invalid → 422 code `draft_invalid` with `detail` (parser errors, ≤ 2000 bytes), nothing stored. Usage of every call (also failed parses) goes into `agent_usage` with `task_id NULL` in its own statement, before the answer. Provider refused the key → 422 field `key_id` (the existing `keyRefused` sentence); other provider failure → 502 code `provider`; timeout → 504 code `timeout`; rate limit → 429 code `rate_limited` (no `Retry-After`).
5. Store and return `tasks.Draft` (200, as `{"data": …}` like every session route), including `Summary` (`checks` is always `[]` while `config.Parse` refuses `checks`) built from the parsed config and `NewFileURL` (`Options.GitHubWebURL`). `GET /api/projects/{slug}/preview-config/draft?repo=owner/name` returns the stored one, or 404.
6. The key's Usage (`GET /api/agent-keys/{id}/usage`) shows draft rows: `LEFT JOIN tasks`, and each item gets `"kind": "task"|"draft"` (`task` stays `null` for a draft or a task the caller may not see).
7. `ponytail:` comment on the draft: a single model call over quoted files, not an agent turn exploring the repo; upgrade path is an agent-only turn in a runner container (no services) once one exists.

#### 3.3.1 `coding.Completer`

Implemented in new files `backend/internal/coding/claude/complete.go` and `backend/internal/coding/codex/complete.go` (`var _ coding.Completer = (*Agent)(nil)`), using the agent's `baseURL` and an HTTP client with no fixed timeout (the caller's context bounds it; the agents' 15 s `Check` client is not reused).

- Claude: `POST {base}/v1/messages`, headers `x-api-key`, `anthropic-version: 2023-06-01`, `content-type: application/json`; body `{model, max_tokens, system, messages:[{role:"user", content: prompt}]}`; text = concatenated `text` blocks; usage `input_tokens + cache_creation_input_tokens + cache_read_input_tokens`, `output_tokens`.
- Codex: `POST {base}/v1/responses`, `Authorization: Bearer <key>`; body `{model, instructions: system, input: prompt, max_output_tokens, store: false}`; text = the `output_text` parts of `message` output items; usage `usage.input_tokens`, `usage.output_tokens`.
- 401/403 → `coding.ErrKeyRefused`; other non-2xx → error with the status and at most 300 bytes of the provider's error message, never the key. Tested with `httptest` servers.

### 3.4 Install admins from the stored App (API piece)

When the GitHub source is `stored` and `owner_type = 'User'`, `owner_id` is appended to `cfg.InstallAdmins` in `newApp`, so the person who made the App can manage the local install runner in Settings → Runners. An organization owner adds ids through `SHIPLOG_INSTALL_ADMINS` as before.

### 3.5 Local runner command (API piece)

`shiplog local-runner <name>`: loads config, connects, migrates (same advisory lock as `serve`), then `tasks.Service.EnsureLocalRunner(ctx, name)`:

- An install runner (`workspace_id IS NULL`) with `created_by IS NULL` and that name exists → a new token replaces its `token_hash` (the old one stops at once), same instance. Else create one (as `CreateRunner`, `Shared`, no labels, `created_by NULL`).
- Prints exactly one line of JSON on stdout, `{"token":"slr_…","instance":"…"}`, nothing else on stdout; errors to stderr, exit 1. Name: 1..100 characters.
- No HTTP route: only someone who can exec in the API container (the installer) can call it.

### 3.6 First-run checks (API piece computes; runner piece reports)

`GET /api/setup/checks` (signed in, current workspace) returns `setup.Checks` with items in this order:

| id | ok when | otherwise (`detail`, `action`) |
|---|---|---|
| `github_app` | `cfg.AppEnabled()` | failed, "Create the GitHub App on the setup page." `/setup` |
| `app_installed` | the workspace has a linked installation | failed, "Install the GitHub App on the repositories you want previews of." the existing install link |
| `runner` | a runner this workspace may use (its own, or an install runner when `install_runners` is on) is online (`onlineWindow`) and accepting | failed, "No runner is online. Run deploy/local/install.sh, or add one." `/settings/runners` |
| `isolation` | that runner's `checks.isolation.status = ok` | `failed` with the runner's detail; `pending` when `""` or `pending` ("The runner has not reported it yet.") |
| `memory` | that runner's `max_memory_mib` is 0 or ≥ the workspace's default task memory | failed, "A task needs N MiB; the runner offers M MiB." `/settings/runners` |
| `agent_key` | the caller can use an unpaused key | failed, "Add a Claude or OpenAI API key." `/settings/coding-agents` |

With several runners the best one is used: online, then isolation ok, then most free memory. `ready` = every item ok.

As built: with no runner, `isolation` and `memory` are `pending` ("The runner has not reported it yet."); an isolation status `skipped` counts as `failed`. The install link of `app_installed` (`workspaces.AppInfo.InstallURL`, shared with the workspace page) goes to owners and admins only; a member gets "Ask an owner or admin of this workspace to install the GitHub App." and no action. `agent_key` counts any unpaused key the caller may use in the workspace, whatever its project list (`ponytail:` a key limited to other projects still counts; per-project checks need a project in the request). Titles: "GitHub App created", "GitHub App installed", "A runner is online", "Network blocking works", "The runner has enough memory", "A coding agent key". `GET /api/runners` items gain `"checks": runnerapi.Checks`.

## 4. API paths and JSON

| Method and path | Auth | Body → answer |
|---|---|---|
| `GET /api/setup` | public | → `setup.Status` |
| `POST /api/setup/github/manifest` | public + setup token | `setup.ManifestRequest` → `setup.ManifestResponse`; 403 `bad_token`, 409 `setup_closed`, 422 `org`, 429 |
| `GET /api/setup/github/callback?code&state` | state cookie | → 303 `/setup?done=1` or `/setup?error=state\|conversion\|exists\|closed` |
| `GET /api/setup/checks` | session | → `setup.Checks` |
| `POST /api/projects/{slug}/preview-config/draft` | session | `tasks.DraftRequest` → `tasks.Draft`; 404, 409 `key_paused`/`key_limit`, 422 fields or `draft_invalid`, 429, 502 `provider`, 504 |
| `GET /api/projects/{slug}/preview-config/draft?repo=` | session | → `tasks.Draft`; 404 |
| `GET /api/agent-keys/{id}/usage` | session | items gain `kind` |
| `GET /api/runners` | session | items gain `checks` |

Errors use the existing shapes (`httputil.WriteError` → `{"error": …}`, `WriteFieldErrors` → `{"error": …, "fields": {…}}`, `WriteErrorCode` → `{"error": <sentence>, "code": <code>}`). The setup routes put the code in `error` (`bad_token`, `setup_closed`); the draft routes use `code` (`key_paused`, `key_limit`, `draft_invalid` plus `detail`, `provider`, `timeout`, `rate_limited`). The frontend reads the code from either field. The manifest POST has no CSRF check (there is no session in setup mode). Every list stays `[]`, never `null`. The frontend proxy (`frontend/proxy.ts`) makes `/setup` public; `/api/*` already skips it.

## 5. Runner protocol

- `PollRequest.Checks runnerapi.Checks` (`json:"checks"`), sent on every poll. Major stays `"1"`: an older runner sends no `checks` and the API reads zero values ("not reported"). The API decodes strictly, so a milestone 7 runner needs a milestone 7 API; they ship in one release.
- The API answers 400 when `!runnerapi.ValidChecks(req.Checks)` (unknown status, detail over the cap, invalid UTF-8, or a NUL byte, which JSONB rejects) (in `validatePoll`) and stores it in `runners.checks` in the poll's update.
- Runner side: `Isolation` = `pending` until `CheckIsolation` ran, `ok`, or `failed` with the error text cut to `MaxCheckDetail` on a character boundary (it names no secret). `Data` = `skipped` without `SHIPLOG_POSTGRES_ADMIN_URL` and `SHIPLOG_MINIO_URL`, else `pending`/`ok`/`failed` from the data server check. Nothing else changes in the runner.

## 6. Environment

| Name | Where | Default | Meaning |
|---|---|---|---|
| `SHIPLOG_SETUP_TOKEN` | API, worker | `""` | ≥ 32 characters. Opens the setup page while GitHub is not configured (§3.1). Generated by `install.sh`. |
| `SHIPLOG_VERSION` | `deploy/local/.env` | `main` | image tag of all five images (`main`, `sha-<short>`, or `local` after `--build`) |
| `SHIPLOG_IMAGE_PREFIX` | `deploy/local/.env` | `ghcr.io/nayanjaiswal1/shiplog` | images are `<prefix>-backend`, `-frontend`, `-runner`, `-toolchain`, `-agent` |
| `SHIPLOG_PORT` | `deploy/local/.env` | `3000` | dashboard on `127.0.0.1:<port>`; PublicURL `http://localhost:<port>` |
| `SHIPLOG_PREVIEW_PORT` | `deploy/local/.env` | `8090` | preview links `http://{host}.preview.localhost:<port>` |
| `SHIPLOG_KUBE_PORT` | `deploy/local/.env` | `6443` | the k3s API on `127.0.0.1` only |
| `SHIPLOG_SUBNET`, `SHIPLOG_API_IP` | `deploy/local/.env` | `172.30.77.0/24`, `172.30.77.10` | the compose network and the API's fixed address, which the runner pod calls (pods cannot resolve compose names) |
| `SHIPLOG_BUILD_SSH` | `install.sh --build` | `$SSH_AUTH_SOCK` | `docker build --ssh default=<this>`: a key or agent with read access to kit |

Generated once into `deploy/local/.env` (mode 600, never overwritten, missing keys added): `POSTGRES_PASSWORD`, `SHIPLOG_JWT_SECRET`, `SHIPLOG_COOKIE_SECRET`, `SHIPLOG_ENCRYPTION_KEY`, `SHIPLOG_SETUP_TOKEN` (each 32 random bytes hex, from `/dev/urandom`). The existing `.gitignore` rule `.env` covers it; `deploy/local/kubeconfig` is added to `.gitignore`.

## 7. Local install (install piece)

### 7.1 Topology: `deploy/local/compose.yaml` (project name `shiplog`)

| Service | Image | Notes |
|---|---|---|
| `postgres` | `postgres:17.7-bookworm` | volume `pg`; healthcheck `pg_isready`; not published |
| `backend` | `<prefix>-backend:<version>` | `serve`; fixed `SHIPLOG_API_IP`; `SHIPLOG_ADDR=0.0.0.0:8080`, `SHIPLOG_PUBLIC_URL=http://localhost:<port>`, `SHIPLOG_TRUSTED_PROXIES=<subnet>`, `SHIPLOG_SYNC_WORKERS=0`, `SHIPLOG_AGENT_WORKER=0`; read-only root, `/tmp` tmpfs; not published (the web app proxies `/api`); healthcheck `/readyz`. Named `backend` because the web image's rewrites are built for `http://backend:8080`. |
| `worker` | same | `worker`, `SHIPLOG_SYNC_WORKERS=2`, `SHIPLOG_AGENT_WORKER=1` |
| `web` | `<prefix>-frontend:<version>` | `127.0.0.1:<port>:3000` |
| `k3s` | `rancher/k3s:v1.34.13-k3s1` (the CI pin) | `privileged` (stated in docs/install.md, roadmap "Cost"); `server --disable=traefik --disable=metrics-server --disable=servicelb`; volume `k3s`; tmpfs `/run`, `/var/run`; `127.0.0.1:<preview port>:30080` and `127.0.0.1:<kube port>:6443`; `../../deploy` mounted read-only at `/shiplog/deploy` |

Everything binds `127.0.0.1` only (security §7). No AI test browser (`chrome`), no shared data servers: task data runs as containers inside each task (`ponytail:` note in the compose file: add `deploy/data` when previews need the shared Postgres's template copies). Secrets come from `.env` through `environment:` keys; nothing secret is in the compose file.

### 7.2 `deploy/local/install.sh` (bash, `set -euo pipefail`, shellcheck-clean, idempotent)

Flags: `--build` (build the five images locally as `<prefix>-*:local` from this checkout, agent with `BASE=<prefix>-toolchain:local`, using `SHIPLOG_BUILD_SSH`), `--version <tag>`, `--yes` (no prompts), `--reset-runner` (new runner token), `-h`. Steps, each safe to repeat:

1. Check `docker` and `docker compose` ≥ 2.20 (for `--wait`); refuse with a message on less than 6 GiB of Docker memory (`docker info`).
2. Create or complete `deploy/local/.env` (§6); flags overwrite `SHIPLOG_VERSION`/port settings only.
3. Pull, or with `--build` build, the five images; `docker compose up -d --wait`.
4. Wait for the k3s node to be Ready; import the runner, toolchain and agent images into k3s's containerd (`docker save … | docker compose exec -T k3s ctr -n k8s.io images import -`; pods then use them with the default `IfNotPresent`).
5. Write `deploy/local/kubeconfig` (server `https://127.0.0.1:<kube port>`, mode 600).
6. Runner: when the Secret `shiplog-runner` is missing (or `--reset-runner`), `docker compose exec -T backend /shiplog local-runner local` (§3.5), then create the Secret and the `shiplog-runner-instance` ConfigMap from its JSON. Always apply the `shiplog-runner` ConfigMap: `SHIPLOG_URL=http://<api ip>:8080`, `SHIPLOG_PREVIEW_URL=http://{host}.preview.localhost:<preview port>`, `SHIPLOG_DEFAULT_IMAGE` and `SHIPLOG_AGENT_IMAGE` at `<version>`, `SHIPLOG_DATA_NAMESPACE=""`, `SHIPLOG_MAX_TASKS=3`, `SHIPLOG_MAX_MEMORY_MIB` = 60 % of Docker's memory minus 3072 MiB for shiplog and k3s (at least 2048), and `SHIPLOG_TASK_MEMORY_MIB` = min(4096, that). The same min is written to `.env` as `SHIPLOG_TASK_DEFAULT_MEMORY_MIB` for the API and worker, so the default task fits the runner (else on 6 to 11 GiB no task would ever be claimed and the `memory` check would fail). Then the overlay `deploy/local/runner` (of `deploy/runner`: a `NodePort` Service on 30080 → the runner's 8080, `IfNotPresent`) is rendered with `kubectl kustomize`, its one runner image line swapped for `<prefix>-runner:<version>` (kustomize takes no tag parameter; the committed file stays clean), and applied; `rollout restart` when a Secret or ConfigMap changed without a template change, `rollout status` (180 s). Every `kubectl` of the script runs as `docker compose exec -T k3s kubectl` (the host needs none). `SHIPLOG_PORT`, `SHIPLOG_PREVIEW_PORT`, `SHIPLOG_KUBE_PORT` in the environment replace those lines in `.env`; `curl` is required.
7. Print the next step: in setup mode `http://localhost:<port>/setup#token=<setup token>` (a fragment, so the token is not sent in requests or logged), else `http://localhost:<port>`.

### 7.3 `deploy/local/uninstall.sh`

`docker compose down` (data and cluster kept; `install.sh` resumes). `--purge` also removes the volumes (`-v`), `deploy/local/kubeconfig` and, after a prompt or `--yes`, `deploy/local/.env`. Removing the k3s volume removes every task namespace with it. Images are kept; the docs give the `docker image rm` line.

### 7.4 Docs

`docs/install.md` (new): requirements, one command, first run (setup page, sign in, install the App, the App setting "Expire user authorization tokens" switched off (§12), add a key, Getting started checks, draft a config), preview links, upgrade (back up with `docker compose exec postgres pg_dump`, `install.sh --version …`; migrations run at start; the runner rolls out with `Recreate`; previews keep running), uninstall, start over with another GitHub App (`DELETE FROM install_github_app`), troubleshooting (Docker Desktop memory, port in use, `*.localhost` resolution), and what the k3s container's privileges mean. `README.md` gets a short install section linking to it. `docs/open-source.md`: tick nothing that is not done; mark progress on "Two ways to install" and "Sign-in for self-hosters".

### 7.5 CI job `install` (in `.github/workflows/ci.yml`)

On `ubuntu-latest`, timeout 60 min, the kit access action for `--build`:

1. `shellcheck deploy/local/*.sh` and `shellcheck -S warning deploy/runner/check-policy.sh` (it splits `$as` on purpose, SC2086 at info level). `.gitattributes` keeps `*.sh` LF on any checkout.
2. `deploy/local/install.sh --build --yes`; then `curl` `/api/setup` through the web port: `mode` is `setup`.
3. Within 3 minutes `psql` in the `postgres` container reads `checks->'isolation'->>'status' = 'ok'` for the runner `local` (the runner polled the API from inside k3s and network blocking works there).
4. `deploy/runner/check-policy.sh <instance>` with `KUBECONFIG=deploy/local/kubeconfig`.
5. Run `install.sh --yes` again: one runner row, `.env` unchanged (checksum), runner Ready.
6. `uninstall.sh --purge --yes`: no container, volume or network of project `shiplog` is left.
7. On failure: compose logs, `kubectl get pods -A`, events.

## 8. UI (web piece)

All screens: loading, empty and error states, 375 px, light and dark, the kit UI components (`@nayanjaiswal1/kit/ui/*`; `frontend/shared/ui` does not exist) and tokens, `ui-design` and `ai-bug-guard` skills.

1. **`/setup`** (public, `frontend/app/setup/`): reads `GET /api/setup`. Setup mode: the token field (prefilled from `#token=`, then the fragment is removed with `history.replaceState`), "Your account" or "An organization" (`.segmented`, animated) with the org login, **Create GitHub App** → `POST …/manifest` → submits a hidden form (`method=post`, `action=post_url`, field `manifest`) to GitHub. `?done=1`: "Restarting…" while re-rendering the page every 2 s, whose server reads `GET /api/setup` (no data fetching in `useEffect`) (stop after 2 minutes with an error and a retry), then **Sign in with GitHub**. `?error=…`: one sentence per code and a retry. Ready mode: "Setup is done" with the App (`app`), and a link to sign in. Not webhooks: a note that PRs are checked every minute.
2. **Login page**: when `GET /api/setup` says `mode: setup`, show "Finish setup" linking to `/setup` instead of the sign-in buttons.
3. **Getting started** (`frontend/app/(app)/get-started/`): the `setup.Checks` items with status, detail and the action as a link (external links open in a new tab). A link to it in the app navigation; the tasks page shows a one-line callout to it while `ready` is false.
4. **Draft** on the project's Preview page (`projects/[slug]/secrets/`): shown to every workspace role (owners, admins and members are all of them); repo select (the project's repos), key select (usable keys; none → link to Settings → Coding agents), optional model; **Draft it for me** (busy up to 100 s); the stored draft on load (`GET …/draft?repo=`). Result: "What will run" from `summary`, the YAML in a code block, **Copy**, and **Create the file on GitHub** (`new_file_url`, hidden when `""`), and the sentence that nothing runs until it is in the repo and approved.
5. **Runners** (`settings/runners`): each runner shows its isolation and data checks.
6. **Key usage** (`settings/coding-agents/[id]`): `kind: "draft"` rows read "Config draft".

TypeScript types in `frontend/lib/types.ts` mirror `setup.Status`, `setup.ManifestResponse` (manifest as `Record<string, unknown>`), `setup.Checks`, `tasks.Draft`, `Runner.checks`, `AgentKeyUsage.kind`.

## 9. Pieces and ownership

Disjoint; a piece edits only its files (new files in its folders included). `docs/tasks/roadmap.md` and `openspec/changes/m7/*` are not edited by any piece: each reports what it built and any contract deviation, and the merge step updates them.

| Piece | Owns |
|---|---|
| `api` | `backend/internal/setup/**` (not `types.go`), `backend/internal/config/**`, `backend/cmd/shiplog/**`, `backend/internal/tasks/runners.go` (+ new `runners_m7_test.go`), `docs/hosting.md` |
| `draft` | `backend/internal/tasks/draft*.go` (+ `draft_prompt.md`, tests), `backend/internal/tasks/agentkeys.go`, `backend/internal/tasks/http.go`, `backend/internal/coding/claude/complete*.go`, `backend/internal/coding/codex/complete*.go`, `backend/internal/github/trees*.go`, `docs/tasks/config.md`, `docs/tasks/security.md` |
| `install` | `deploy/local/**`, `.github/workflows/ci.yml`, `.gitignore`, `README.md`, `docs/install.md`, `docs/open-source.md`, `backend/internal/preview/runner/**`, `backend/cmd/shiplog-runner/**`, `deploy/runner/README.md` |
| `web` | `frontend/**` |

## 10. Not in milestone 7

- A Docker runtime without k3s (design "Kubernetes first, Docker second"): only if k3s in Docker fails on Docker Desktop.
- The sample project, a public README journey for strangers, public images and the rest of the open-source checklist (milestone 8).
- An agent turn that explores the repo for the draft (§3.3 step 7), and committing the draft for the user (it needs Contents write on a branch; the user commits it).
- Shared data servers, the AI test browser and HTTPS in the local install.
- Changing the GitHub App after setup from the dashboard.

## 11. Tests (each must fail if its logic breaks)

- **api:** config: setup token length, `CLIENT_ID` no longer required with a token; DB tests: the stored App fills the config and is ignored under `env`; the callback refuses a wrong or missing state, stores once, answers `exists` the second time (conversion against an `httptest` GitHub); the manifest answer for loopback (hook sent with `active: false`, `default_events: []`) and for https; `setup_closed` in ready mode; `bad_token`; `EnsureLocalRunner` creates once and rotates the token (old token no longer authenticates) on the second call; poll stores `checks` and answers 400 on invalid ones; `GET /api/setup/checks` for a workspace with no runner, with an online runner whose isolation failed, and all ok; the restart loop picks up a row inserted while running in setup mode.
- **draft:** both `Complete` implementations against `httptest` (text, usage, 401 → `ErrKeyRefused`, the key not in any error); file selection (never `.env`, caps); fence stripping; an invalid first answer retried once with errors, an invalid second answer → `draft_invalid` with usage still stored; usage row with `task_id NULL` and the day limit refusing the next draft; Usage list `kind`; codex without a model → 422.
- **install:** `runner` Go tests for the `Checks` sent (pending before the isolation check, failed with a cut detail, skipped data); the CI job of §7.5 (cannot run here).
- **web:** unit tests for the setup page's fragment token reading and the check list ordering helpers if any logic exists; typecheck, lint, tests.

## 12. Open owner decisions

- **Image visibility.** The local install pulls `ghcr.io/nayanjaiswal1/shiplog-*` by default, which needs the GHCR packages public or a `docker login ghcr.io`; `--build` needs read access to private kit. Making packages public is the owner's call.
- **Sign-in tokens of the made App.** GitHub Apps expire user tokens after 8 hours unless "Expire user authorization tokens" is turned off in the App's settings (the manifest cannot set it). The docs and the `/setup` done screen tell the installer to turn it off; storing refresh tokens instead needs a kit `oauth` change. Confirm.
- **App owner as install admin** (§3.4) when the App belongs to a personal account. Confirm.
- **Privileged k3s container** on the user's machine, and the k3s API published on `127.0.0.1:6443`. Confirm.
- **Draft cost:** a draft uses the person's key with `claude-opus-5-5` by default (up to two calls of 8000 output tokens). Confirm the default model, or name a cheaper one.
- **Docker Desktop on Windows and macOS** (roadmap §7 "Proves") cannot run in CI here; the owner checks the install there.
- Still open from earlier milestones: fresh public history vs the existing one, installing `deploy/data` on the real cluster, GitHub App write permissions on the owner's App, and all real-cluster checks.
