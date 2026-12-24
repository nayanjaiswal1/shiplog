# Milestone 8 contract: release readiness (no publishing)

Status: binding for the pieces of milestone 8. Change this file first, in the same PR, and say why. Sources: [roadmap §8](../../../docs/tasks/roadmap.md#8-public-release), [open-source checklist](../../../docs/open-source.md), [security](../../../docs/tasks/security.md), [config](../../../docs/tasks/config.md), [spec §6](../../../docs/tasks/spec.md), milestones [1a](../run-project-preview/contracts.md) to [7](../m7/contracts.md).

## 1. Owner decisions applied (2026-12-23)

- Postgres for `deploy/data` is 17, pinned to the exact tag `postgres:17.7-bookworm`. Every Postgres image in the repo uses that tag (today `deploy/k8s/k3s/postgres.yaml` still says `postgres:17-alpine`: the hygiene piece fixes it).
- MinIO stays, pinned to `quay.io/minio/minio:RELEASE.2025-04-22T22-12-26Z` (last community release), cluster-internal behind its NetworkPolicy; the `ponytail:` upgrade note in `deploy/data/minio.yaml` (source-built image or another S3 server) is already there. Nothing to change.
- Toolchain image `ghcr.io/nayanjaiswal1/shiplog-toolchain`, tags `:main` and `:sha-<short>`, built by CI on main (already in `ci.yml`). Nothing to change.
- kit stays private. CI reads it with `KIT_DEPLOY_KEY`; MindForge previews with the `KIT_READ_TOKEN` project secret. Docs say so plainly: a stranger cannot build from source until kit is readable (§9).
- Licence Apache-2.0. `LICENSE` already exists (commit `7f97bab`) and is **not touched**. No per-file headers: the docs require none. New files get no header.
- Nothing is published, pushed, made public; no GitHub or repo setting changes; no `docker`, `kubectl` (against any cluster), `ssh` or GitHub API write. Cluster tests sit behind `//go:build cluster` and must pass `go vet -tags=cluster ./...`.

## 2. Schema, types, API, protocol, env

Milestone 8 needs none of them, so none are written:

- **No migration.** The last one stays `017_tasks_m7.sql`. No piece adds a migration.
- **No shared Go types.** The pieces share only file paths (§3) and the CI patterns (§6.2).
- **No API path or JSON shape change, no runner protocol change** (`runnerapi` major stays 1), **no new env var**.

A security fix that would need any of these is **not built** in this milestone: the security piece writes it under "Open" in its section of [tasks.md](tasks.md) with the threat, the file and the proposed change, and reports it. A fix that keeps every shape (an extra check, a tighter limit, a missing test) is built.

## 3. Fixed paths other pieces may link to

| Path | Written by |
|---|---|
| `SECURITY.md` | security |
| `examples/notes/README.md`, `examples/notes/.shiplog/preview.yml` | sample |
| `.shiplog/preview.yml` (shiplog's own) | sample |
| `docs/README.md`, `docs/first-task.md`, `docs/extending.md`, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md` | docs |
| `.gitleaks.toml`, CI job `hygiene` | hygiene |

Links to these may be written before the file exists; all exist after the merge.

## 4. Sample project (sample piece)

### 4.1 `examples/notes`

A tiny full-stack app a stranger copies into a new repo of their own to try a first preview. No dependencies to install (no `package.json`, no lockfile): Bun's built-in server and `Bun.SQL` only, so it runs on the default toolchain image (`deploy/toolchain/Dockerfile`: Go, Node 22, Bun 1.4, Python 3, psql).

| File | What |
|---|---|
| `README.md` | What it is; how to try it: copy this folder into a new GitHub repo (its root must hold `.shiplog/`), install your shiplog GitHub App on it, add the repo to a project, approve the config, start a task such as "add a delete button". |
| `.shiplog/preview.yml` | §4.2 |
| `api/server.ts` | `GET /ready` (200 once `SELECT 1` works), `GET /api/notes` (newest first, at most 100, `[]` when empty), `POST /api/notes` `{text}` (1..500 characters after trim, else 422 `{"error":"text"}`), 201 with the note. Reads `DATABASE_URL`, `PORT`. Parameterised SQL only. |
| `web/server.ts` | Serves `web/index.html`; forwards `/api/*` to `API_URL` (method, body, status kept). Reads `API_URL`, `PORT`. |
| `web/index.html` | One page: list and add notes; plain HTML/CSS/JS, readable at 375 px, `prefers-color-scheme` dark. Text is inserted with `textContent`, never `innerHTML`. |
| `db/schema.sql` | `CREATE TABLE IF NOT EXISTS notes (id bigserial PRIMARY KEY, text text NOT NULL CHECK (length(text) BETWEEN 1 AND 500), created_at timestamptz NOT NULL DEFAULT now())` |
| `db/seed.sql` | Three made-up notes. |

### 4.2 `examples/notes/.shiplog/preview.yml`

Uses only keys the parser accepts today. Shape (exact commands follow the env the runner gives `migrate`, read from `backend/internal/preview/runner/steps.go` and the data step; do not guess):

```yaml
version: 1
services:
  api:
    dir: api
    run: bun --watch server.ts
    port: 8080
    ready: /ready
    env: { DATABASE_URL: "${postgres.url}", PORT: "8080" }
  web:
    dir: web
    run: bun --watch server.ts
    port: 3000
    public: true
    env: { API_URL: "${services.api.url}", PORT: "3000" }
data:
  postgres:
    version: 17
    migrate: <runs db/schema.sql with psql against the template database>
    seed: [db/seed.sql]
```

### 4.3 shiplog's own `.shiplog/preview.yml`

Backend (`go run`, or `air` pinned and installed by `prepare` like the MindForge example) and frontend (`bun run dev`), Postgres 17, `prepare.secrets: [KIT_READ_TOKEN]` (kit is private). Env names exactly as `backend/internal/config/config.go` and `docs/hosting.md` read them; every development secret is a `${random.*}`; the API starts in setup mode (`SHIPLOG_SETUP_TOKEN: ${random.setup}`) since a preview has no GitHub App. `SHIPLOG_PUBLIC_URL` from `${preview.url}` (the API reads no CORS variable: its allowed origin derives from `SHIPLOG_PUBLIC_URL`); the frontend gets `NEXT_ALLOWED_DEV_ORIGINS: ${preview.url}`, which `frontend/next.config.ts` cuts to its full host name (Next matches the whole Origin host name; `${preview.host}` is only the first DNS label) for `allowedDevOrigins`, so `next dev` accepts its HMR socket on the preview host. The API accepts an http `SHIPLOG_PUBLIC_URL` only on loopback or `*.localhost` hosts (`config.IsLoopbackHost`), so the preview URL must be https or `*.localhost`. A short comment at the top says what was checked (parsed only; not yet run on a cluster).

### 4.4 Test

`backend/internal/preview/config/examples_test.go`: `config.Parse` on both files (paths relative to the package, like the existing MindForge test at `config_test.go:485`) succeeds, and asserts the public service and the `data.postgres` block are what §4.2 says. Fails if either file stops parsing.

## 5. Security pass (security piece)

### 5.1 Evidence table

Add to `docs/tasks/security.md` a section **"9. Where each answer is proved"**: one row per row of §4 (threats) and per row of §5.2 (controls), columns *Threat*, *Code* (package/file and function), *Test* (exact Go/TS test name, or "manual" / "–"), *Runs in* (`unit`, `db` (needs `TEST_DATABASE_URL`, runs in CI), `cluster` (`//go:build cluster`, run by the k3d CI job `cluster`, not on every machine), `ci-install` (the `install` job), `manual`). Every name in it must exist (`go test -list` / grep). §8's first box is ticked only if every row's *Runs in* is `unit`, `db` or `ci-install`; otherwise it stays open with the cluster rows named.

### 5.2 What to check (each item: read the code, then test or fix)

1. **Workspace scope:** every SQL query in `internal/tasks`, `internal/setup` and the runner routes is scoped to the caller's workspace/user or the authenticated runner; every handler checks the role the spec gives (owner/admin for keys, secrets, approvals, runners). One DB test per gap found.
2. **Runner auth:** every `/api/runner/*` route needs a runner token, compared by hash; a runner only reads tasks, secrets and pushes it claimed; fork tasks get 409 on secrets.
3. **Gateway** (`internal/coding/gateway`): pass only in the provider's header and prefix, refused on the other provider's paths, header allow-list exactly as security.md §5.1, revoked at once on Stop/Pause/Delete (also mid-request), request limit, no key in any error or log.
4. **Push** (`preview/runner/push.go`, `gitscripts.go`): bundle root `shiplog-base`, first-parent replay, no hooks, `GIT_CONFIG_NOSYSTEM=1`, fresh `HOME`, branch rules (never base, first push creates only, no force), token only in the Job's Secret, bundle URL secret per push and deleted after.
5. **Containers** (`preview/runtime/kubernetes`): non-root, no capabilities, no privilege escalation, RuntimeDefault seccomp, no service account token, no host paths, limits on memory/CPU/pids/ephemeral storage; NetworkPolicy present before a preview starts.
6. **Proxy** (`preview/proxy`): shiplog cookies stripped both ways, preview sign-in cookie host-only and signed (constant-time compare, `runnerapi/ticket.go`), public preview refused without sign-in, preview host names random.
7. **Approval:** config approval tied to the file's sha256 and the image; a changed file needs approval again; fork commits need an owner/admin per commit.
8. **Redaction:** known secret values replaced in logs, events and messages before storing.
9. **Delete:** only things with both a record and the runner's mark are deleted.
10. **Input bounds:** request body limits on every JSON route, lengths of names/prompts/branches, path rules of `config.Parse` (`..`, absolute, links).
11. **Setup flow** (`internal/setup`): token compare constant-time, state cookie, conversion code format, nothing secret logged.
12. **Deploy** (`deploy/runner`, `deploy/agent`, `deploy/local`): RBAC least privilege, admission policy, the runner's own securityContext, images pinned; the local install listens on 127.0.0.1 only.
13. **Web** (`frontend/app/(app)/tasks`): agent output and logs rendered as text (no `dangerouslySetInnerHTML` on untrusted text), external links `rel="noopener noreferrer"`, no secret value ever sent to the browser.

Fix rule: a fix comes with a test that fails without it. §2 limits apply. A person still has to review push, gateway, delete and approval code (security.md §8): that box stays open.

### 5.3 `SECURITY.md`

How to report: GitHub private vulnerability reporting on this repository ("Security" tab → "Report a vulnerability"); what to include; no public issues for vulnerabilities. Supported versions: the latest `main` only (no releases yet). What container isolation does **not** protect against (security.md §1, §4 "What stays possible", §5.3 CLI logins, §7 installs), in plain words. Link to `docs/tasks/security.md`. Enabling private reporting is a repo setting: owner (§9).

## 6. Public hygiene (hygiene piece)

### 6.1 Remove or genericise

| Item | Change |
|---|---|
| `deploy/deploy-k3s.sh` | Generic single-node k3s script. `SHIPLOG_DOMAIN` is required (fail with a message); no domain, machine or tunnel named. It renders a throwaway overlay in `mktemp -d` on top of `deploy/k8s/k3s` that sets the ConfigMap's `SHIPLOG_PUBLIC_URL` and the Gateway/HTTPRoute host, and applies that. `KIT_KEY` stays (kit is private). shellcheck-clean where shellcheck exists; else `bash -n`. |
| `deploy/k8s/k3s/*` | Host `shiplog.example.com`; comments describe "one k3s machine with Traefik", not the maintainer's box; Postgres `postgres:17.7-bookworm` (§1). This also gives the Kubernetes files their Postgres (open-source.md "Two ways to install"). |
| `.claude/skills/repo-cleanup/` | Deleted from the repo (machine-specific; the maintainer keeps a user-level copy). |
| `.claude/skills/ai-bug-guard/SKILL.md`, `test-audit/SKILL.md` | No home-folder path: "your bugfix log, if you keep one". |
| `backend/internal/core/testdata/lms.json`, `lms-CHANGELOG.md`, `golden_test.go` | Replaced by a made-up fixture (`testdata/sample.json`, `testdata/sample-CHANGELOG.md`, repo `acme/notes`), test `TestGoldenChangelog`, covering the same behaviours: release-please changelog entries match compare's features/fixes per range, PRs omitted by design (chore, docs, ci, refactor, test, release PRs, non-conventional titles) are logged not failed, a PR merged after the release PR was drafted. Hand-written, small (≤ 60 PRs). |
| `backend/cmd/golden-fixture/` | Deleted (it only snapshots the private repo; the fixture is now hand-written). Remove any Makefile/doc reference. |
| `backend/internal/core/classify_test.go`, `internal/manifest/manifest_test.go` | Repo `nayanjaiswal1/lms` → `acme/notes`; titles or paths that reveal the private product replaced by made-up ones with the same classification. |
| `docs/hosting.md`, `docs/tasks/design.md`, `docs/tasks/spec.md`, `openspec/changes/run-project-preview/**` | "the ideapad" → "a test k3s machine" (keep the measured numbers); `shiplog.sadhaklab.in` → "the maintainer's hosted instance". |
| `docs/screenshots/*` | Looked at, each one. A screenshot showing private repo names, PR titles or people: listed in tasks.md as "re-shoot" (needs a browser and a running app with made-up data: owner); not deleted, the README uses it. |
| `frontend/Dockerfile` | `ENV NEXT_TELEMETRY_DISABLED=1` in build and run stages (open-source.md "Telemetry: none"). |

### 6.2 CI job `hygiene` (`.github/workflows/ci.yml`)

Runs on push and PR like the others, `permissions: contents: read`, no secrets, no kit access (so a contributor's PR can pass it):

1. Checkout with `fetch-depth: 0`.
2. Secret scan: gitleaks pinned to an exact v8 release (find it with `go list -m github.com/zricethezav/gitleaks/v8@latest`; a public read), run as `go run github.com/zricethezav/gitleaks/v8@<version> git --redact --config .gitleaks.toml .` over the fetched history. Setup-go pinned the same way as the `backend` job.
3. Personal-details scan: fails if `git grep -nIiE 'sadhaklab|ideapad|[A-Za-z]:\\Users\\|/home/nayan|100\.88\.31\.' -- . ':!.github/workflows/ci.yml' ':!openspec/changes/m8/contracts.md'` finds anything (both files quote the pattern).

`.gitleaks.toml`: `[extend] useDefault = true`, an allowlist for exactly the test-key paths the scan finds today (found on 2026-12-24: `backend/internal/runnerapi/m6_test.go` and `backend/internal/tasks/m6_test.go` with fake keys, and the history-only `backend/pkg/secrets/secrets_test.go`; `backend/internal/tasks/secrets_test.go` is not flagged), each with a comment. Run the scan locally with the same command before committing; the job must be green on this branch's tree. History keeps `lms.json` and the old files: that is the "fresh history" decision (§9).

## 7. Docs for strangers (docs piece)

| File | Content |
|---|---|
| `README.md` | Rewritten for a stranger, ≤ 150 lines: what shiplog is (release tracking from GitHub, and Tasks: an AI agent edits a project in an isolated container with a live preview), one picture, status (pre-release; kit private and images not public yet, so install needs access the maintainer gives), install (`deploy/local/install.sh`, link `docs/install.md`), first task (link `docs/first-task.md`, sample `examples/notes`), security limits in two sentences + link `SECURITY.md` (security.md §8 last box), contributing, licence Apache-2.0 (`LICENSE`). Developer setup moves to `CONTRIBUTING.md`. |
| `CONTRIBUTING.md` | Dev setup (from the old README: make db/env/dev-backend/dev-frontend/test, `make check`), layout, coding rules in short (from CLAUDE.md, without the maintainer's commit identity), conventional commits and PR titles, tests (`TEST_DATABASE_URL`, cluster tag), kit is private today (what that means for contributors), how security issues go to `SECURITY.md`. |
| `CODE_OF_CONDUCT.md` | Contributor Covenant 2.1, full text; enforcement contact: the maintainer through their GitHub profile (https://github.com/nayanjaiswal1). A dedicated address is an owner decision (§9). |
| `.github/ISSUE_TEMPLATE/bug_report.yml`, `feature_request.yml`, `config.yml` | Issue forms (version/commit, install kind, steps, expected/actual, logs with secrets removed). `config.yml`: `blank_issues_enabled: false`, a contact link to the repo's `security/advisories/new` for vulnerabilities. |
| `.github/pull_request_template.md` | What and why, how it was checked (`make check`, DB tests, cluster tests if any), docs/spec updated, no secrets. |
| `docs/README.md` | Docs index ("docs site": GitHub-rendered Markdown, no generator): install, first task, preview.yml (`docs/tasks/config.md`), hosting, security, extending, design docs. |
| `docs/first-task.md` | spec §6 journey for a stranger: install, setup page and own GitHub App (with the "Expire user authorization tokens" step), add a model key, pick a repo (or the sample), Draft it for me, commit and approve the config, write the first task, open the preview, push and PR. Each step names the screen. |
| `docs/extending.md` | Adding a coding agent (`internal/coding` `Agent` and `Completer`, gateway provider, `codingtest` contract tests) and a data service (`internal/preview/data`, config keys, values, tests), from the code as it is. |
| `docs/install.md` | Link to `docs/first-task.md` after install; nothing else unless wrong. |
| `docs/tasks/config.md` | The reference marks the keys the parser refuses today (`checks`, `services.<name>.image`, `data.postgres.settings`, `data.redis.prefix_env`, globs in `types.ui`) as "not supported yet" in the table (m7 open item); an "Example: sample project" pointing to `examples/notes`. |
| `docs/open-source.md` | Tick what milestone 8 did, with links; the personal-files line rewritten without naming them; "How a stranger will use it" status updated; decisions list = §9. |
| `docs/tasks/roadmap.md` | "Status of milestone 8" section (built / checked here / unverified / open decisions), the two "ideapad" lines made generic. |

Plain words, short sentences, no marketing; every command shown was read from the scripts and Makefile, not guessed.

## 8. Not in milestone 8

Publishing anything; public images; making kit public or copying it in; a fresh-history repo; enabling private vulnerability reporting or any repo setting; the `LICENSE` file (exists, untouched); CLI-login credentials (security.md §5.3; not built yet); FMS and two unrelated open-source projects running from a config (roadmap §8 "Proves": needs a cluster and those repos); a docs site generator; telemetry (there is none); provider terms and the name check (owner).

## 9. Open owner decisions

1. **Licence**: Apache-2.0 decided; `LICENSE` exists. Confirm dependencies' licences allow it (a `go-licenses`/`license-checker` report can be run on request) and give kit a licence if it goes public.
2. **kit public** or copied in: kit is private, so strangers cannot build, and CI for a contributor's PR fails on every job except `hygiene`.
3. **Fresh history**: the existing history still holds `lms.json`, `lms-CHANGELOG.md`, the personal deploy files and the scan's test keys. Recommended: publish a fresh repo with one clean first commit.
4. **Images public** on GHCR (`shiplog-backend`, `-frontend`, `-runner`, `-agent`, `-toolchain`), or build locally by default.
5. **Enable private vulnerability reporting** on the repo when it goes public (SECURITY.md relies on it); a dedicated security/conduct e-mail address if wanted.
6. **Test keys in `secrets_test.go`**: confirm they were never used anywhere (allowlisted by `.gitleaks.toml`).
7. **Screenshots** listed as "re-shoot" in tasks.md, with made-up data.
8. **Sample as a template repo**: publish `examples/notes` as its own GitHub template repo so "Use this template" replaces copying; then Getting started can link it.
9. **Provider terms** for Claude Code and Codex with a user's own login, and the **name** "shiplog".
10. **Person review** of push, gateway, delete and approval code (security.md §8).
11. **Commit identity in `CLAUDE.md`** names the maintainer's account; keep it (maintainer's agents) or move it out of the public file.
12. Carried from milestone 7: GHCR visibility for the local install, App token expiry setting, App owner as install admin, privileged k3s on the user's machine, draft default model, Docker Desktop checks, the loopback manifest hook against github.com.

## 10. Pieces and ownership

Disjoint; a piece touches nothing outside its list. Each piece ticks only its own section of [tasks.md](tasks.md).

| Piece | Owns |
|---|---|
| **docs** | `README.md`, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `.github/ISSUE_TEMPLATE/**`, `.github/pull_request_template.md`, `docs/README.md`, `docs/first-task.md`, `docs/extending.md`, `docs/install.md`, `docs/open-source.md`, `docs/tasks/config.md`, `docs/tasks/roadmap.md` |
| **sample** | `examples/**`, `.shiplog/preview.yml`, `backend/internal/preview/config/examples_test.go` |
| **security** | `SECURITY.md`, `docs/tasks/security.md`, `backend/internal/tasks/**`, `backend/internal/setup/**`, `backend/internal/runnerapi/**`, `backend/internal/coding/**`, `backend/internal/preview/**` (except `config/examples_test.go`), `backend/cmd/shiplog-runner/**`, `deploy/runner/**`, `deploy/agent/**`, `deploy/local/**`, `frontend/app/(app)/tasks/**` |
| **hygiene** | `.github/workflows/ci.yml`, `.gitleaks.toml`, `deploy/deploy-k3s.sh`, `deploy/k8s/**`, `frontend/Dockerfile`, `.claude/skills/**`, `backend/internal/core/testdata/**`, `backend/internal/core/golden_test.go`, `backend/internal/core/classify_test.go`, `backend/internal/manifest/manifest_test.go`, `backend/cmd/golden-fixture/**`, `Makefile`, `docs/hosting.md`, `docs/tasks/design.md`, `docs/tasks/spec.md`, `docs/screenshots/**` (read only), `openspec/changes/run-project-preview/**` |

## 11. Checks (each piece, before its commit)

- Go: `gofmt -l`, `go build ./...`, `go vet ./...`, `go vet -tags=cluster ./...`, `go test` of the touched packages (DB tests with `TEST_DATABASE_URL=postgres://shiplog:shiplog@127.0.0.1:55432/shiplog?sslmode=disable`).
- Frontend (security piece, if it touches `frontend`): `bun x tsc --noEmit`, `bun x vp lint`, tests.
- Shell: `bash -n`, and shellcheck if installed. YAML: parsed.
- hygiene: the gitleaks command and the personal-details `git grep` of §6.2 pass on the tree.
- docs: every relative link in the files it owns resolves to a file in the merged tree (§3).
