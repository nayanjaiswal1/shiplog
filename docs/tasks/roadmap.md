# Tasks: roadmap

Status: draft. Riskiest first. Each milestone works end to end, is a few small PRs, and is checked against a real cluster. The work can stop after any of them and still leave something useful.

No dates: milestone 1 is there to find out how hard the rest is.

## Where we are (2026-12-21)

**Done:** the plan, and the network-blocking test on a test k3s machine ([results](../../openspec/changes/run-project-preview/design.md#measured-network-blocking-on-k3s-2026-12-21)). No product code exists yet.

**Next, in order** ([task list](../../openspec/changes/run-project-preview/tasks.md)):

1. ~~Prove that a waiting first container closes the half-second gap (0.2b).~~ Done 2026-12-22: it works.
2. Run MindForge by hand in a temporary `shiplog-test` namespace, at most 4 GB; measure memory and start time; delete the namespace (0.3 to 0.5).
3. Extend the first feature's spec and task list with its dashboard part: first tables, API, runner connection, three simple screens. They still describe a command-line version only.
4. Build milestone 1.

**Owner decisions still open:**

- ~~Make `kit` public, with its history, under Apache-2.0?~~ Decided 2026-12-23: kit stays private. MindForge previews read it with the `KIT_READ_TOKEN` project secret ([config.md](config.md#private-packages-kit_read_token)).
- ~~Licence for shiplog~~ Decided 2026-12-23: Apache-2.0 ([`LICENSE`](../../LICENSE)). Still open: a fresh public history or the existing one ([open-source.md](../open-source.md#decisions-for-the-owner)).

**Agreed on 2026-12-22:** AI keys stay encrypted in shiplog and in the runner's memory. The agent gets only a pass for its own task and provider, through the gateway. Keys can be paused, limited, replaced and deleted, with effect on the next request. Subscription logins are allowed but warned about, and an admin can turn them off. Details: [security.md](security.md#5-model-credentials).

**Limits agreed so far:** nothing goes public without the owner's yes; existing apps on the test k3s machine are not changed; the build machine's `docker` command points to another server, so do not create previews there.

### Status of milestone 1b, data and MindForge (2026-12-23)

**Built** (branch `feat/tasks-m1b`, [task list](../../openspec/changes/m1b/tasks.md)): the full `preview.yml` format (`image` optional, `prepare`, `data.postgres`, `data.redis`, `data.minio`, `${secrets.*}`), the project secrets API and page, the runner secrets route, Kubernetes Jobs with Secrets and the upload step, prepared archives and no-code pods, egress to the data namespace, the toolchain Dockerfile and its CI build entry, shared Postgres (template, closed-then-opened task copies, REVOKE, extensions) and MinIO (bucket, policy, login, seeded tag), `deploy/data`, the runner steps (secrets, prepare with secret scan, template Job, task data, Redis, redaction, delete and repair), and Start preview on project pages. Review fixes of 2026-12-23: no task database accepts a connection before its `REVOKE`, a fresh task starts no service before its prepared archive, repair keeps archives in use, the MinIO seed survives a failed pass or restart, and the runner closes its Postgres pool.

**Checked here:** `go vet` (also `-tags=cluster`), `go build`, all Go tests including the Postgres DB tests, `go mod tidy`, and the frontend typecheck, lint and tests.

**Unverified:** nothing has run on a cluster. The runtime and MinIO cluster tests (tasks 3.6, 4.5), `check-policy.sh`, the toolchain image build, the dashboard at 375 px and in both themes, and MindForge end to end (section 7) wait for CI or the owner.

**Open decisions (owner):**

- ~~Licence and visibility of kit~~ Decided 2026-12-23: kit stays private; MindForge uses the `KIT_READ_TOKEN` project secret (`prepare.secrets`).
- ~~Toolchain image registry and owner~~ Decided 2026-12-23: `ghcr.io/nayanjaiswal1/shiplog-toolchain`, tags `:main` and `:sha-<short>`, built by CI on main; `SHIPLOG_DEFAULT_IMAGE` stays `ghcr.io/nayanjaiswal1/shiplog-toolchain:main`. Package visibility is still the owner's.
- Installing `deploy/data` on the real cluster (Postgres and MinIO admin Secrets `shiplog-data-postgres`, `shiplog-data-minio`, runner Secret `shiplog-runner-data`), the PVC sizes (20 Gi each) and the storage class: owner action, tasks 7.1 to 7.3.
- ~~Which MinIO release tag to pin~~ Decided 2026-12-23: keep `RELEASE.2025-04-22T22-12-26Z`, the last community image, cluster-internal only ([deploy/data](../../deploy/data/README.md#minio-image)). Still open: whether its licence (AGPL) is acceptable for this deployment.
- The cluster tests (runtime 3.6, MinIO 4.5) and running MindForge end to end can only be run by CI or the owner on a real cluster.
- New Go dependencies `minio-go` and `madmin-go/v3` (data piece); the owner may prefer a different MinIO admin approach.
- `cmd/shiplog-runner` wires `data.NewPostgres` and `data.NewMinIO` by their contract signatures; any later merge of the data or runner pieces must run `go build ./...` and `go vet -tags=cluster ./...` before ticking task boxes.
- Still open from 2026-12-22 (the Postgres major was decided on 2026-12-23: the shared server runs 17): whether MindForge's `migrate` works with only `DATABASE_URL`/`PG*` set (else a `data.postgres.env` key, a contract change); public browser links to MinIO files (not in 1b); and the security trade-offs (the runner holds the shared Postgres superuser login, secret values sit as env values in task Deployment specs, the upload scan does not open nested archives or encoded forms).

### Status of milestone 2, Claude in the task (2026-12-23)

**Built** (branch `feat/tasks-m2`, [task list](../../openspec/changes/m2/tasks.md), [contract](../../openspec/changes/m2/contracts.md)): agent keys (add with a check, edit, pause, replace, delete, limits, usage), messages, Stop and the live chat over SSE, prompt in Start preview, the runner's turns (pass on stdin, `--resume`, timeout, redaction), the model gateway (pass per turn, real key only in the runner's memory, model and rate limits, usage), the code volume shared by services and the agent, port 0 services, the agent Dockerfile and manifests. Review fixes: secrets are redacted before any cut and in their JSON-escaped forms; NUL never reaches Postgres; usage of a deleted key no longer blocks a task's other usage; a turn run again after a runner restart keeps its earlier events; an agent container that never starts fails the task with its reason.

**Checked here:** `gofmt`, `go vet` (also `-tags=cluster`), `go build`, all Go tests including the Postgres DB tests, `go mod tidy`, and the frontend typecheck, lint and tests.

**Unverified:** nothing has run on a cluster or against the real Claude API. The cluster tests (3.4), the dashboard at 375 px and in both themes (4.4) and the real-cluster checks (section 5) wait for CI or the owner.

**Open decisions (owner):**

- Real cluster checks (tasks.md §5) need the owner with a cluster and a real Claude API key: an edit shows in the preview without a restart, `--resume` keeps memory, no key is readable inside the agent container, Stop and Pause cut in-flight requests.
- Pin the exact `@anthropic-ai/claude-code` version in `deploy/agent/Dockerfile`, and record that version's real stream-json output into `coding/claude/testdata`; the current recording is hand-made.
- Agent image registry and owner (`ghcr.io/nayanjaiswal1/shiplog-agent`) and publishing it through CI; nothing is pushed or published here.
- A storage class that binds ReadWriteOnce volumes is required (k3s local-path works); the owner confirms `SHIPLOG_STORAGE_CLASS` for their clusters.
- Product choices to confirm: code is downloaded once per task, so a later `CODE_URL` change does not download again; usage limits are counted per runner, not shared across runners; the task's creator stands in for the message sender when the poll answer checks key usability; the gateway pass is not bound to a source pod; an agent not ready in 300 s fails the whole task.
- Frontend checks: `node_modules` were missing earlier; they are now installed here and typecheck, lint and tests pass.
- The merge of `feat/tasks-m1b` into `feat/tasks-m2` had conflicts in `kubernetes.go`, `kube.go` and `go.sum`, resolved as the union of both sides; build, vet, `vet -tags=cluster` and the tasks DB tests pass. Nothing was pushed.

### Status of milestone 3, many tasks and data choices (2026-12-23)

**Built** (branch `feat/tasks-m3`, [task list](../../openspec/changes/m3/tasks.md), [contract](../../openspec/changes/m3/contracts.md)): task settings with layered merge and sources, resolve ("What will be created"), Postgres and MinIO per task as containers or on the shared servers, shared backends with UI-only tasks and growth to full stack, workspace and person limits with a queue limit, fair claims, the runner's cleanup ledger with leftovers and repair, disk checks, and the dashboard pieces (filters, settings, details, ledger, runners, task limits). Review fixes: a shared backend downloads its code as its oldest open user, so UI-only tasks work without a GitHub App installation; all env values together are capped at 32 KiB as JSON (API and form) so settings always fit their column; a shared backend takes no messages or Stop and has no preview link or Open button.

**Checked here:** `gofmt`, `go vet` (also `-tags=cluster`), `go build`, all Go tests including the Postgres DB tests, `go mod tidy`, and the frontend typecheck, lint and tests.

**Unverified:** nothing has run on a cluster. Cluster tests for data containers (tasks 2.9) are not written yet, the dashboard at 375 px and in both themes (3.5) needs a browser, and the real-cluster checks (section 4) need the owner or CI.

**Open decisions (owner):**

- Backend-only task type (spec §7: frontend from the base branch) is left out of M3. Settings.Type accepts only full or ui. Confirm, or schedule it.
- Shared Redis with data.redis.prefix_env is not in M3: every task gets its own Redis container. Confirm, and say when a per-prefix Redis login is wanted.
- When a UI-only task grows to full stack and memory is short, it fails with the reason instead of asking first (spec §9). Confirm that this is acceptable until milestone 4.
- A shared backend that has users is not updated to a newer base commit. A new one starts only once its users are gone (contract §5.2 ponytail). Confirm, or require in-place update when no UI task is working.
- Growth is detected only from the agent's file_changed events. A file changed by a shell command is not seen; the shared backend still never runs it. Confirm the trade-off.
- The backend URL a UI-only task gets has a path prefix (`<code port>/backend/<task>/<secret>/<service>`). Apps that drop the path of their backend URL must use full stack. Check that MindForge's frontend keeps the path.
- Data container images: `postgres:{version}-bookworm` and the pinned MinIO release `quay.io/minio/minio:RELEASE.2025-04-22T22-12-26Z` (AGPL; same pin as deploy/data). Confirm the images and the licence for this deployment.
- The local cleanup ledger lives in DataDir, which is an emptyDir. It survives a runner crash but not a deleted pod. Decide whether the runner gets a small PVC.
- Defaults to confirm: API ceilings of 8192 MiB memory and 20480 MiB disk per task, 20 queued tasks per person, runner `SHIPLOG_MAX_MEMORY_MIB=0` (no total memory limit unless the admin sets one, design suggests 60% of free memory).
- Resolve uses the servers of the workspace's most recently seen runner. With several runners, the claiming runner's choices may differ from what resolve showed.
- Still open from earlier milestones: kit visibility and licence, the shiplog licence, registries for the toolchain and agent images, installing deploy/data on the real cluster. Also the real-cluster checks in m3/tasks.md section 4 (data isolation of three tasks, killing the runner at every step, UI-only growth, fair turns), which need the owner or CI.

### Status of milestone 4, templates, settings, compare, many machines (2026-12-24)

**Built** (branch `feat/tasks-m4`, [task list](../../openspec/changes/m4/tasks.md), [contract](../../openspec/changes/m4/contracts.md)): task templates (personal, workspace and project, a default per project, built-ins "UI change", "Bug fix" and "New feature"), layered settings (project default, template, task) with agent, model, rules, prompt text before and after, and labels; Duplicate and Compare; runner labels, draining ("Stop new tasks") and install runners shared by every workspace that allows them, with a fair claim across workspaces; three MCP tools (`create_task`, `task_status`, `send_task_message`); the dashboard pieces (Start dialog with template picker and sources, Settings → Templates, Runners and Task limits switch, task details). Review fixes of 2026-12-24: install admins are matched on the immutable GitHub account id, not the login (a renamed or unregistered login can no longer be taken over); a retry with the same idempotency key returns the first task before templates or ceilings are read again; resolve no longer reports the project default under itself when it is the chosen template; the project page offers Start preview only when a runner is usable (install runners count only while the workspace allows them); tasks stored before M4 show the built-in agent instead of a blank one.

**Checked here:** `gofmt`, `go vet` (also `-tags=cluster`), `go build`, all Go tests including the Postgres DB tests, `go mod tidy`, and the frontend typecheck, lint and tests.

**Unverified:** nothing has run on a cluster. The dashboard at 375 px and in both themes (4.6) needs a browser, and the real-cluster checks (section 5: labels across two runners, draining, two workspaces isolated on one install runner, prompt to delete with a template) need the owner or CI.

**Open decisions (owner):**

- Install admins: `SHIPLOG_INSTALL_ADMINS` is empty by default, so nobody can create install runners until the owner names the admins. It now takes numeric GitHub account ids (`users.github_id`), not logins, so a renamed login cannot be taken over.
- Install runners are on by default for every workspace (`workspaces.install_runners DEFAULT true`). Confirm, or flip the default to opt-in. An install runner holds several workspaces' agent keys in memory and runs their tasks on one cluster, which suits trusted team self-hosting (spec §13.2) but not a public service.
- Runner labels are set by admins in the dashboard, not reported by the runner (no protocol change). Confirm, or add a `SHIPLOG_RUNNER_LABELS` runner env.
- The claim now uses one global advisory lock for the whole install (marked ponytail). Its ceiling is claim throughput; switch to per-workspace locks taken in id order if that becomes a bottleneck.
- Built-in templates "Backend change" and "Try two agents" are left out until there is a backend-only type and a second agent (milestone 6). Model effort, checks, "When finished" and changing rules or labels after start are also not in M4.
- Templates may hold env values, which every member can see. The spec only says "secrets cannot be stored in a template", and the UI warns. Decide whether to forbid env in templates entirely.
- Only owners and admins can set a project's default template, because it changes everyone's tasks on that project. The spec only says members edit their own project templates. Confirm.
- Compare lists changed files from the agent's `file_changed` events, not a git diff, so files changed by shell commands are missed until milestone 5's changes endpoint.
- A UI-only task with labels waits if its shared backend is already on a runner without those labels. Confirm this edge case is acceptable.
- Still open from earlier milestones: kit visibility and licence, the shiplog licence, registries for the toolchain and agent images, installing `deploy/data`, and all real-cluster checks (m4 tasks.md §5) that need the owner or CI.

### Status of milestone 5, GitHub PRs with preview links (2026-12-24)

**Built** (branch `feat/tasks-m5`, [task list](../../openspec/changes/m5/tasks.md), [contract](../../openspec/changes/m5/contracts.md)): the GitHub provider (scoped push token, idempotent PR open, open-PR list with ETag, one upserted comment); the API (Create PR and Push changes, the drafted PR, the changes list, the delete guard for unpushed work, runner push token and push report that opens the PR, work reports, webhook and one-minute check queuing PR preview syncs, fork approval, the project PR previews switch); the runner (workspace git with hooks off, bundle, a clean push Job that holds the token, replays the work onto the real base and never forces); the dashboard (Create PR dialog, push status line, PR chip, Changes tab, PR column, PR preview page with fork approval, PR previews switch); Postgres 17 and the MinIO pin in `deploy/data`. Review fixes of 2026-12-24: the PR's base branch is refused as the push target (API 422 and the dialog), and a task's first push only creates a branch, so shiplog never fast-forwards `main` or someone else's branch; turning PR previews on queues previews of PRs already open (at once, and the one-minute check's ETag now depends on the previews flag).

**Checked here:** `gofmt`, `go vet` (also `-tags=cluster`), `go build`, all Go tests including the Postgres DB tests and the push script against local repos, `go mod tidy`, and the frontend typecheck, lint and tests.

**Unverified:** nothing has run on a cluster or against GitHub, and CI has not run the new image tags. The dashboard at 375 px and in both themes (tasks.md 4.5) needs a browser; the real checks (tasks.md §6: open, push, close and fork on a test repo; a hostile git hook cannot get the token; nothing is force-pushed; a PR made elsewhere gets a preview) need the owner or CI.

**Open decisions (owner):**

- GitHub App permissions: the App must be changed to Contents: write and Pull requests: write (and subscribed to `pull_request` events), and each installation must approve ([hosting.md](../hosting.md#write-access-for-tasks-milestone-5)); owner action on GitHub, not done here.
- No GitHub deployment status in M5 (design §12 names one); the PR comment carries the link. Confirm, or schedule it with the Deployments permission.
- The PR body is drafted from the agent's last reply rather than a dedicated drafting turn (ponytail). Confirm.
- Changed files are stored on the task as numstat metadata (paths and line counts, never content), deviating from design §15 "asked from the runner and not stored". Confirm.
- The workspace's base commit is synthetic (code arrives as a GitHub tar archive) and the push Job replays the agent's commits onto the real base; files with `export-subst` that the agent edits may fail to apply. Confirm, or move to a real clone through a clone Job with a clone token.
- Pushes and PRs require the GitHub App installation; workspaces in user-token mode cannot push (a user's token is never handed out). Confirm.
- Pushes are explicit (Create PR / Push changes); a task with an open PR does not auto-push after each turn. Confirm or ask for auto-push.
- Not in M5: "Open as task" on PRs made elsewhere, automatic draft PRs ("When finished"), patch download on delete, "N commits behind" / Update, base-branch config for PRs changing `.shiplog/` (per-hash approval still applies).
- Postgres pin `postgres:17.7-bookworm` chosen from known releases without network access; bump to the newest 17.x patch before installing. A `deploy/data` volume made by 16 needs a fresh PVC or `pg_upgrade`.
- MinIO: confirm the exact last community release tag to pin (current pin `RELEASE.2025-04-22T22-12-26Z`) and that its AGPL licence is acceptable.
- The one-minute check keeps ETags in memory (one full fetch per repo after an API restart) and lists at most 300 open PRs per repo (ponytail).
- Still open from earlier milestones: installing `deploy/data` on the real cluster, registries and publishing for the toolchain and agent images, and all real-cluster checks (m5 tasks.md §6: open/push/close/fork on a test repo, a hostile git hook cannot get the token) need the owner or CI.

### Status of milestone 6, fast start, sleep and Codex (2026-12-24)

**Built** (branch `feat/tasks-m6`, [task list](../../openspec/changes/m6/tasks.md), [contract](../../openspec/changes/m6/contracts.md)): Codex as a second agent (adapter `internal/coding/codex` on `codex exec --json` with resume, Codex/OpenAI keys checked with `GET /v1/models`, `agents.All()` in both binaries, the agent image pins `@openai/codex@0.147.0`); the gateway takes a Bearer pass, forwards only the provider's own headers and counts OpenAI Responses usage from every `response.*` end event (completed, incomplete, failed), from the tail of a line or body too long to parse whole, and estimates a billed answer that has none, so task and day token limits stay closed; switching agent with a written handover (409 `agent_busy` while a message is queued or running); sleep after the idle time (5..1440 min) and wake on a page visit, a message, a push, the backend route or a UI-only task that needs its asleep shared backend, with the waking page kept until the task is ready again; asleep tasks and "Keep" after 14 days; waiting workspaces (one per project used in the last 24 h), taken by reporting the namespace first and never given back once that report may have been stored; the bare repo cache with a read-only clone token; project images rebuilt by age; the dashboard (agent choice and switch, Codex keys, asleep and waking states, Sleep after setting, Fast start section). An Anthropic key pasted as an OpenAI key is refused before it is sent anywhere.

**Checked here:** `gofmt`, `go vet ./...` (also `-tags=cluster`), `go build ./...`, all Go tests including the Postgres DB tests (contracts §11, plus the review fixes: incomplete and oversized Responses streams, a stream without usage, the `sk-ant-` key as Codex, a UI task waking its asleep backend, the waking route, a lost take report), `go mod tidy`, and the frontend typecheck, lint and tests.

**Unverified:** nothing has run on a cluster or against OpenAI. `codex/testdata/turn.jsonl` is hand-made, not recorded; whether Codex 0.147.0 honours `CODEX_API_KEY` and `OPENAI_BASE_URL` together and which request headers it needs is unchecked. That `codex exec` sends nothing anywhere but `OPENAI_BASE_URL` needs the egress logs of a real turn; the agent image has not been built. `check-policy.sh` for the pool label swap, the dashboard at 375 px and in both themes, and m6 tasks.md §6 (Codex turn and resume, switching keeps code and history, measured speed goals, sleep and wake, a waiting workspace holds no secret) need the owner or CI.

**Open decisions (owner):**

- Building a project's own Dockerfile in the cluster (BuildKit, roadmap §6) is left out of M6: it needs privileges that conflict with Pod Security restricted. Confirm, or schedule it with a rootless BuildKit design.
- Asleep tasks still count toward runner and workspace memory limits (no overcommit), and data containers (task Postgres/Redis/MinIO) keep running while asleep because their data lives in the pod. Spec §12 says sleeping previews free memory first: confirm the safe version or ask for overcommit with a wake that waits for room.
- Waiting workspaces are namespaces with `LabelPool` that the runner deletes on repair without an API record (they hold no data or secrets): an explicit exception to design §13 rule 6. Confirm.
- Waiting workspaces and the bare repo cache need a GitHub App installation (read-only clone token per fetch); user-token workspaces fall back to GitHub's archive and get no pool. Confirm.
- The runner image changes from distroless/static to `alpine:3.22` with git, to run the bare repo cache. Confirm, or prefer a pure-Go git library (new dependency).
- Codex: pinned `@openai/codex@0.147.0`, API-key auth through `CODEX_API_KEY` and `OPENAI_BASE_URL` via the gateway; whether the CLI honours both and which request headers it needs is a real check (needs an OpenAI key and a cluster). The first recording is hand-made. CLI subscription logins (ChatGPT/Claude) are not in M6.
- Agent switch is allowed only when no message is queued or running (409 `agent_busy`) and the new agent gets a written handover (<= 8 KiB) instead of the old session. Confirm the handover content in contracts §3.3.
- Defaults to confirm: idle time 30 min (5..1440, no "never"), ask to delete after 14 days asleep with Keep resetting the clock, `SHIPLOG_POOL_SIZE` 1 per project used in the last 24 h, `SHIPLOG_POOL_MAX` 4, project image max age 7 days, repo cache 4096 MiB.
- Wake rule: only navigation requests (`Sec-Fetch-Mode` navigate or none) wake a sleeping preview; background fetches get 503 without waking. Every non-live-reload request counts as a visit while awake, so an app that polls its API keeps itself awake. Confirm.
- A billed answer whose usage cannot be read (a stream cut before its last event) is counted as an estimate of about 3 bytes a token of request and answer; it over-counts rather than letting the limits open. Confirm.
- Still open from earlier milestones: MinIO AGPL acceptability for this deployment, a fresh public history vs the existing one for the licence, installing `deploy/data` on the real cluster, publishing the toolchain and agent images (package visibility), GitHub App write permissions, and all real-cluster checks (m6 tasks.md §6: Codex turn and resume, switching keeps code and history, measured speed goals, sleep/wake, waiting workspace holds no secret).

### Status of milestone 7, one-command install (2026-12-24)

**Built** (branch `feat/tasks-m7`, [task list](../../openspec/changes/m7/tasks.md), [contract](../../openspec/changes/m7/contracts.md)): setup mode with `SHIPLOG_SETUP_TOKEN` (the API, health, runner routes and `/api/setup*` work before GitHub exists); the GitHub App manifest flow (setup page, state cookie, conversion, the App stored sealed in `install_github_app`, restart into ready mode in process for `serve` and `worker`); `shiplog local-runner <name>`; runners report their isolation and data checks on every poll, shown in Settings → Runners; Getting started with six first-run checks; "Draft it for me" (one or two model calls over quoted repo files, `config.Parse` with one retry, usage counted with no task, shown as "Config draft"); `deploy/local` (compose with Postgres, API, worker, web and a privileged k3s; the runner overlay; `install.sh` and `uninstall.sh`), the CI job `install`, `docs/install.md`. Merge fixes: a task's default memory and the runner's per-task memory are capped by what the local runner offers (on a 6 GiB Docker no task fitted before); the Getting started install link goes to owners and admins only and reuses the workspace page's link builder; `.gitattributes` keeps `*.sh` LF; `/setup` listed as public in the frontend gating rule. Review fixes: the App manifest always sends `hook_attributes` (`active: false` with the loopback URL when there is no webhook), because GitHub defaults `active` to true and then needs a URL; a runner check `detail` with a NUL byte is a 400, not a 500 from JSONB; `TestRestartIntoStoredApp` waits until the server answers in setup mode before storing the App (it was flaky under load).

**Checked here:** `gofmt`, `go vet ./...` (also `-tags=cluster`), `go build ./...`, all Go tests including the Postgres DB tests (contracts §11 api, draft and runner cases), `go mod tidy`, and the frontend typecheck, lint and tests; the public `/setup` and `/login` pages in Chrome against a stand-in API.

**Unverified:** nothing in `deploy/local` has run: no `docker`, `kubectl` or shellcheck on the build machine, so the first CI `install` run is the first real test (bash in the backend image for its healthcheck, the Secret through `/dev/stdin`, `ctr images import`, the runner pod reaching `172.30.77.10`, the NodePort on 127.0.0.1). No real GitHub App was made through the manifest, no draft ran against a real model, and the signed-in screens were not seen in a browser (375 px, both themes).

**Open decisions (owner):**

- Image visibility: by default the local install pulls `ghcr.io/nayanjaiswal1/shiplog-*` images. That needs either public GHCR packages or a `docker login ghcr.io`. The `--build` option instead needs read access to the private kit. Making packages public is an owner decision.
- Sign-in tokens of the App made by the manifest flow: GitHub Apps expire user tokens after 8 hours unless "Expire user authorization tokens" is turned off in the App's settings, and the manifest cannot set this. The docs and the setup screen tell the installer to turn it off. The other option is to store refresh tokens, which needs a kit oauth change. Confirm which.
- Should the owner of a personal-account App automatically become an install admin, so they can manage the local install runner? Confirm.
- The install runs a privileged k3s container on the user's machine and publishes the k3s API on 127.0.0.1:6443. Confirm this is acceptable.
- Draft cost: drafts use the person's own key with `claude-opus-5-5` by default, with up to two calls of 8000 output tokens each. Confirm, or name a cheaper default model.
- Codex keys with no model list must name a model to draft. No Codex default model is assumed. Confirm, or give a default.
- Docker Desktop on Windows and macOS (roadmap §7 "Proves") cannot run in CI here. The owner checks the install on those.
- The MinIO pin is already as decided and the local install runs no shared data servers (`deploy/data`). Confirm that leaving them out of the local install is acceptable.
- The manifest's inactive webhook with a loopback URL (`hook_attributes.active: false`) is untested against github.com: confirm once that GitHub accepts it and creates the App.
- Smaller: the draft rate limit (10 an hour) is counted per API process; the 6 GiB check is exact, and Docker Desktop's "6 GB" may report slightly less; `docs/tasks/config.md`'s reference still shows keys the parser refuses (`checks`, `data.postgres.settings`, `data.redis.prefix_env`, a glob in `types.ui`).
- Still open from earlier milestones: fresh public history vs the existing one, installing `deploy/data` on the real cluster, write permissions on the owner's GitHub App, and all real-cluster checks.

### Status of milestone 8, release readiness without publishing (2026-12-24)

**Built** (branch `feat/tasks-m8`, [task list](../../openspec/changes/m8/tasks.md), [contract](../../openspec/changes/m8/contracts.md)): docs for strangers: a short [README](../../README.md), [CONTRIBUTING.md](../../CONTRIBUTING.md) with the developer setup, the [code of conduct](../../CODE_OF_CONDUCT.md) (Contributor Covenant 2.1), issue forms with blank issues off and a private security link, a pull request template, a [docs index](../README.md), [first-task.md](../first-task.md) (the spec §6 journey screen by screen) and [extending.md](../extending.md) (coding agents and data services); [config.md](config.md) marks the keys the parser refuses as "not supported yet" and points to the sample. The sample project [examples/notes](../../examples/notes/README.md) and shiplog's own `.shiplog/preview.yml`, both parsed by a test. Review fixes for shiplog's own preview: the frontend's `NEXT_ALLOWED_DEV_ORIGINS` now gets `${preview.url}`, cut to its full host name by `next.config.ts` (it got only the first DNS label, so the HMR socket was refused on every non-`localhost` preview), and the API accepts an http `SHIPLOG_PUBLIC_URL` on `*.localhost` hosts (`config.IsLoopbackHost`), so the local install's `http://<host>.preview.localhost` preview starts; a plain-http nip.io preview URL still needs https for shiplog's own preview. A security pass over the items of contract §5.2, the evidence table in [security.md §9](security.md) and [SECURITY.md](../../SECURITY.md). Public hygiene: generic k3s script and manifests (`SHIPLOG_DOMAIN` required, Postgres pinned to `postgres:17.7-bookworm`), a made-up changelog fixture, no machine-specific skill or home paths, `NEXT_TELEMETRY_DISABLED=1`, and the CI job `hygiene` (gitleaks with `.gitleaks.toml`, and a scan for personal details) that needs no secret and no kit.

**Checked here:** each piece runs the checks of contract §11 before its commit and ticks its section of the [task list](../../openspec/changes/m8/tasks.md) only after they ran; that list says what ran. For the docs: every relative link resolves, the issue forms parse as YAML, and every command shown was read from the Makefile and the scripts.

**Unverified:** nothing was published or pushed, and no cluster, Docker or GitHub write was used. The sample and shiplog's own config are parsed, not run on a cluster. The cluster-tagged tests compile but did not run here. No stranger has installed it from the README yet (§8 "Proves"), and FMS and two unrelated open-source projects have not been run from a config (they need a cluster and those repos).

**Open decisions (owner),** also in [open-source.md](../open-source.md#decisions-for-the-owner) (contract §9):
- Licence: Apache-2.0 is decided and `LICENSE` exists (left untouched). Still to do: confirm every dependency's licence allows it, and choose a licence for `kit` if it goes public.
- `kit` public or copied into shiplog: `kit` is private, so strangers cannot build, and a contributor's PR fails every CI job except `hygiene`.
- Fresh public history or the existing one: the old history still holds `lms.json`, `lms-CHANGELOG.md`, the personal deploy files and the test keys. Recommended: a fresh repo with one clean first commit.
- Make the GHCR images public (backend, frontend, runner, agent, toolchain), or make the install build locally by default.
- Turn on GitHub private vulnerability reporting when the repo goes public (`SECURITY.md` relies on it); optionally a dedicated security and conduct address.
- Confirm the test keys in `secrets_test.go` were never used anywhere (`.gitleaks.toml` allowlists them).
- Re-shoot the screenshots the hygiene piece lists, with made-up data (needs a browser and a running app).
- Publish `examples/notes` as a GitHub template repo, so Getting started can link to it.
- Check the provider terms for Claude Code and Codex with a user's own login, and check the name "shiplog" for conflicts.
- A person reviews the push, gateway, delete and approval code (security.md §8).
- The commit identity in `CLAUDE.md` names the maintainer's account: keep it or move it out of the public file.
- Carried from milestone 7: GHCR visibility for the local install, the App's user-token expiry setting, the App owner as install admin, the privileged k3s container, the draft's default model, the Docker Desktop checks, and testing the loopback manifest hook against github.com.
- The real deploy now needs `SHIPLOG_DOMAIN` set when running `deploy/deploy-k3s.sh`, because the domain is no longer in the repo.

## Order

**The dashboard comes first.** From milestone 1 on, everything is started and seen in the dashboard. Each milestone adds to the same screens, so there is always something real to use.

| # | In the dashboard you can | Depends on |
|---|---|---|
| 1 | Press Start on a project, open its live preview, delete it | – |
| 2 | Write a prompt, watch Claude work, see the preview change | 1 |
| 3 | Run several tasks at once, with shared or separate data | 1 |
| 4 | Use templates, all settings, compare, limits for each person and team | 2, 3 |
| 5 | Open a PR and see its preview link | 4 |
| 6 | Start fast, sleep, and use Codex | 4 |
| 7 | Install it on one computer with one command | 6 |
| 8 | Install it from GitHub as a stranger | 5, 7 |

## 1. A preview from a config file

Full detail: [run-project-preview](../../openspec/changes/run-project-preview/proposal.md).

- **Builds:** config reader, Kubernetes runtime, the runner's limited rights, data, proxy, record and cleanup; the first tables and API, the runner connection, and three simple screens: task list, start a preview, task page with preview, logs and delete
- **Proves:** MindForge starts and can be used; two run at once; delete leaves nothing; private addresses blocked; the runner cannot touch other namespaces
- **Measures:** first and later start times; memory for one and two previews
- **Stop and think if:** network rules or the runner's limited rights do not work on k3s, or one MindForge preview needs more than about 5 GB

## 2. Claude edits, the preview updates

- **Builds:** agent container, Claude adapter, common events, model gateway with a pass for each task (real key never in the container), pause and delete of keys, prompt box and live chat on the task page, continue a session
- **Proves:** an edit is visible without a restart; a follow-up message remembers the first; no key or token can be read inside; **Stop** and **Pause** cut off a running request at once
- **Decides:** whether one process for each message feels fast enough

## 3. Separate data, by rule

- **Builds:** shared-or-new rules with reasons, template databases, UI-only tasks and shared backend, switch to full stack, limits, repair loop
- **Proves:** three tasks cannot read each other's data; killing the runner at every step still ends clean; a UI-only task that edits backend code gets its own backend first

## 4. Complete dashboard

- **Builds:** limits and fair turns, several runners, all remaining screens from [spec.md](spec.md#10-screens), templates and settings merge, live events
- **Proves:** a task from prompt to delete without a terminal; every state shown correctly; 375px, light and dark; one user cannot see another workspace's tasks; two people with different projects work at once; a second runner takes tasks
- **Order inside:** new task with all settings → templates → limits → compare
- **Design:** screens reviewed with the `ui-design` skill before they are built

## 5. GitHub

- **Builds:** new App permissions and the approval message, bundle and push, PR creation, one comment, webhooks and one-minute check, fork approval
- **Proves:** open, push, close and fork on a test repo; a hostile git hook cannot get the token; nothing is ever force-pushed

## 6. Fast start and Codex

- **Builds:** project images (kept `prepare` result, rebuilt by content and age), a bare repo cache, waiting workspaces, sleep and wake, Codex adapter, switching agents. Building a project's own Dockerfile moved out (contract §10).
- **Proves:** speed goals in [spec.md](spec.md#15-version-1-is-done-when) met, or corrected with a reason; Codex passes the same contract test as Claude
- **Note:** if milestone 1 shows slow starts, project images move earlier

## 7. One-command install

- **Idea to prove:** run a small k3s inside Docker, as the k3d tool does. People without a cluster then use the same Kubernetes version, and no second runtime has to be built or maintained.
- **Builds:** Docker Compose file with web, API, Postgres and k3s with the runner; first-run checks
- **Proves:** the same journey on Linux and on Docker Desktop for Windows and macOS; network blocking works there too
- **Cost:** the k3s container needs elevated rights on that computer and some memory of its own, to be measured
- **If it fails:** build the separate Docker runtime described in [design.md](design.md#kubernetes-first-docker-second)

## 8. Public release

- **Builds:** one-command install, first-run checks, "draft it for me", sample project, docs
- **Proves:** someone who did not build it installs it from the README; shiplog, FMS and two unrelated open-source projects also run from a config file; [open-source checklist](../open-source.md) complete

## How AI builds it

1. **Spec first.** Each feature gets a folder in `openspec/changes/`: why, requirements with scenarios, design, tasks. The owner approves it before code.
2. **Checks before code.** Each scenario becomes a test or a written manual check. "Done" means it was run and the output was seen.
3. **Small PRs.** One numbered group of tasks for each PR; it must be reviewable in one sitting.
4. **A fresh reviewer.** A new AI session, without the builder's conversation, reviews each PR against the spec.
5. **A person reviews** anything that touches credentials, push, delete, approval or network rules.
6. **One coding agent at a time** until milestone 3. The interfaces still move, and parallel work would conflict.
7. **When the spec is wrong**, change the spec in the same PR and say why. Do not quietly build something else.
8. **After a milestone**, move the finished requirements to `openspec/specs/` and write the measured numbers into these documents.

Skills already in use cover the rest: `ai-bug-guard` before and after a change, `ai-code-testing-framework` for tests, `ui-design` for screens. No other process framework is added on top.

From milestone 5, shiplog builds shiplog: its own tasks run as tasks.
