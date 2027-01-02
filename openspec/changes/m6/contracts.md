# Milestone 6 contract: fast start, sleep, Codex

Status: binding for the pieces of milestone 6. Change this file first, in the same PR, and say why. Sources: [design §4, §5, §7.5, §7.6, §7.7, §8, §10, §13](../../../docs/tasks/design.md), [security §4, §5, §6](../../../docs/tasks/security.md), [spec §7, §10, §11, §12, §15](../../../docs/tasks/spec.md), [roadmap §6](../../../docs/tasks/roadmap.md#6-fast-start-and-codex), milestones [1a](../run-project-preview/contracts.md) to [5](../m5/contracts.md).

Written and committed with this file (the pieces must not change them without changing this file):

| File | What |
|---|---|
| `backend/internal/store/migrations/016_tasks_m6.sql` | All schema of the milestone (§2) |
| `backend/internal/runnerapi/m6.go` (+ `m6_test.go`); `PollRequest.Cache`, `PollResponse.Pool`, `Task.Namespace`, `StateReport.Namespace`, `StateAsleep` in `ValidRunnerState` (`protocol.go`); `AgentMessage.Handover`, `MaxHandover` (`agent.go`); `Settings.IdleMinutes` (`m3.go`) | Runner protocol (§5) |
| `backend/internal/coding/coding.go`: `Upstream.KeyPrefix`, `Upstream.Headers`, `Upstream.BaseURLPath`; `codingtest/contract.go` (prefix-aware key check, `BaseURLPath` rule, `turn_finished` may omit the session); `claude.go` sets `Headers` | Coding agent contract (§3.1) |
| `backend/internal/coding/agents/agents.go`; both `cmd/shiplog/app.go` and `cmd/shiplog-runner/main.go` take `agents.All()` | Registry of agent CLIs (§3.1) |
| `backend/internal/preview/runtime/runtime.go` (+ `runtime_test.go`): `Spec.Pool`, `Spec.Asleep`, `Found.Pool`, `LabelPool`, `PoolNamespace` | Runtime contract (§6) |

## 1. Owner decisions applied (2026-12-23, unchanged here)

- Postgres for `deploy/data` is 17, pinned to `postgres:17.7-bookworm` (milestone 5); task Postgres containers use `postgres:{version}-bookworm` with the config's major.
- MinIO stays, pinned to `RELEASE.2025-04-22T22-12-26Z` (the last community image), cluster-internal behind its NetworkPolicy, with the `ponytail:` upgrade note in `deploy/data/minio.yaml` (an image built from source, or another S3 server with the same admin API).
- Toolchain image `ghcr.io/nayanjaiswal1/shiplog-toolchain`, tags `:main` and `:sha-<short>`, built by CI on main. The agent image (now with Codex too) is built on it the same way.
- kit stays private; MindForge previews read it through the `KIT_READ_TOKEN` project secret (`prepare.secrets`).
- Licence Apache-2.0 (`LICENSE`); headers only where the docs require them.
- Nothing is published, pushed, made public, and no GitHub setting is changed by this milestone's build.

## 2. Schema (`016_tasks_m6.sql`, the only migration)

- `agent_keys.provider` and `tasks.agent` also take `'codex'` (constraints `agent_keys_provider_check`, `tasks_agent_check` replaced).
- `tasks.state` also takes `'asleep'` (`tasks_state_check` replaced). New `tasks.asleep_since TIMESTAMPTZ`, with `tasks_asleep_since_check`: set exactly while `state = 'asleep'`. The API writes both in one statement: entering `asleep` sets `asleep_since = now()`, leaving it sets `NULL`, and `POST …/keep` sets `now()` again.
- `tasks.namespace TEXT NOT NULL DEFAULT ''`: the namespace that holds the task when it is an adopted waiting workspace (`runnerapi.ValidNamespace`); `''` = `runtime.Namespace(instance, id)`.
- `task_messages.agent` (`''|claude|codex`, the provider that ran or will run the message; existing rows backfilled from `tasks.agent`) and `task_messages.handover` (≤ 8192 bytes, §3.3).
- `runners.cache JSONB` (≤ 64 KiB, default `{"images": [], "pool": []}`): the runner's last `CacheReport`, replaced on every poll.

No new table. `asleep_since` needs no index: it is read with the task.

## 3. Flows

### 3.1 Codex adapter (agents piece, design §10)

Package `backend/internal/coding/codex`, `const Name = "codex"`, `const DefaultBaseURL = "https://api.openai.com"`, `func New(baseURL string) *Agent` (`""` = default), `var _ coding.Agent = (*Agent)(nil)`. It passes `codingtest.Run` with a recording in `codex/testdata` of the pinned CLI (`@openai/codex@0.147.0` in `deploy/agent/Dockerfile`, beside Claude Code; the recording may be hand-made like Claude's until the owner records a real one, and says so in its README line).

- **Upstream:** `BaseURL` the given base, `KeyHeader "Authorization"`, `KeyPrefix "Bearer "`, `Paths ["/v1/responses"]`, `BaseURLEnv "OPENAI_BASE_URL"`, `BaseURLPath "/v1"`, `KeyEnv "CODEX_API_KEY"`, `Headers` = the request headers the pinned CLI sends that the API needs (canonical form; never `Authorization`, `Cookie` or `Chatgpt-Account-Id`).
- **Check:** `GET {base}/v1/models` with `Authorization: Bearer <key>`; 200 → nil, 401/403 → `coding.ErrKeyRefused`, else a wrapped error.
- **Command:** `codex exec --json --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox [-m <model>] [resume <session>] -`. The prompt goes in on stdin (`-`), never in argv. With `Session == ""` and a `Note`, stdin is `"<shiplog-instructions>\n" + Note + "\n</shiplog-instructions>\n\n" + Prompt` (Codex has no system-prompt flag: design §10.1 "written into the first message"); with a session, stdin is exactly the prompt. `Env` turns off update checks and anything else the CLI sends elsewhere, and never sets `KeyEnv`. As built for 0.147.0 it is empty: `codex exec` makes no update check and its telemetry is only on through `~/.codex/config.toml`, which shiplog never writes (`ponytail:` comment in the adapter; recheck when the pin changes, a future switch may need `-c` arguments here).
- **Parse** (`codex exec --json` JSONL): `thread.started` → `started` (Session = `thread_id`); `item.completed` of `agent_message` → `message`; `reasoning` → `thinking`; `command_execution` → `tool_started` on `item.started` (Tool `shell`, ToolID item id, Input `{"command":…}`) and `tool_finished` on `item.completed` (Output `aggregated_output`, Failed when `exit_code` ≠ 0 or status failed); `file_change` → `tool_started`/`tool_finished` (Tool `apply_patch`) plus one `file_changed` per change, path relative to `/code`; `mcp_tool_call` → `tool_started`/`tool_finished`; `file_change` and `web_search` arrive only as `item.completed`, which emits both `tool_started` and `tool_finished` (an `item.started` of these types is a `raw` event, so a tool never starts twice); `turn.completed` → `turn_finished` with `Usage` (input = `input_tokens`, `CacheReadTokens` = `cached_input_tokens`, output = `output_tokens`); `turn.failed` → `turn_finished` Failed with the error's message; `error` → `error`. Anything else → one whole `raw` event. Session ids are UUIDs (`coding.ValidSession`).
- **Registry:** `agents.All()` adds `codex.Name: codex.New("")`. The API and the runner take it from there; nothing else lists agents except `plan.Agents` (API piece: `["claude", "codex"]`, Claude stays the built-in default).
- **Agent container:** one image (`deploy/agent/Dockerfile`) holds both CLIs. The runner's agent service env holds, for **every** agent in `Options.Agents`, `BaseURLEnv = GatewayBase + BaseURLPath`, so switching agent never restarts the pod. Codex sessions live in `$HOME/.codex` on the persistent home.

### 3.2 Gateway (agents piece, security §5.1)

- A pass is read from `KeyHeader` after `KeyPrefix` (`Authorization: Bearer slp_…`); the forwarded request carries `KeyPrefix + key`. A pass works only with the upstream it was issued for (a Claude pass on `/v1/responses` is refused, and the reverse).
- Forwarded request headers: `Content-Type`, `Accept` and the upstream's `Headers`; every other one is dropped (the fixed `copyHeaders` list goes).
- Usage: also read from OpenAI Responses answers: a JSON body's `usage.input_tokens`/`usage.output_tokens`, and the SSE event `response.completed` (`response.usage`). OpenAI's `input_tokens` already includes cached tokens: count it once.
- Errors keep today's JSON shape (both CLIs read `error.message`).

### 3.3 Switching agent (API piece, design §10.3, spec §7)

- `POST /api/tasks/{id}/messages` takes `"agent": ""|"claude"|"codex"` (`""` = the task's current). A different agent on a task that has one is a **switch**: allowed only with no queued or running message (409 `agent_busy` "Wait for the agent to finish, or stop it, before switching agent."); not for shared backends or PR previews (409 as today).
- In the message's transaction: `tasks.agent`, `settings.agent` (and `sources.agent = "task"`) become the new agent, `agent_session = ''`, `agent_model` = the message's model or `''`, `agent_key_id` = `chooseKey` for the new provider (none → the task needs you: "Choose an OpenAI API key for Codex, or add one in Settings → Coding agents."; Claude's sentence stays). The message row gets `agent` = the new provider and `handover` (below). Every message row gets `agent` = the provider that runs it.
- **Handover** (≤ `runnerapi.MaxHandover` bytes, cut on a character boundary):

```
You are taking over this task from <Claude Code|Codex>. Its session cannot move to you, so this is what happened so far.

Original request:
<first message body, at most 2000 bytes>

Later messages, oldest first:
- <body, at most 300 bytes>          (the 10 newest after the first)

Last reply of <previous agent>:
<the last `message` event of its last done message, at most 2000 bytes>

Changed files:
- <path>                              (tasks.changes, at most 100)
```

Empty sections are left out. The poll's `AgentMessage.Handover` carries it; the runner appends `"\n\n" + Handover` to the turn's note after the rules when the turn starts a new session (the note is cut to `coding.MaxField` as today, so only the handover's tail can be lost).
- The runner keys its in-memory session by provider: a changed `Task.Agent.Provider` starts a new session.
- The chat shows a divider "Switched to Codex" (or Claude) before a message whose `agent` differs from the previous message's.

### 3.4 Sleep and wake (runner piece; API stores the state; design §7.6)

- **Idle time:** `Settings.IdleMinutes` (5..1440; API default `SHIPLOG_TASK_IDLE_MINUTES`, 30; `0` on rows from before milestone 6 means `runnerapi.DefaultIdleMinutes`). A merged settings field like memory: replaced by later layers.
- **Visits** (proxy): every proxied request counts, when it starts, except WebSocket upgrades, `Accept: text/event-stream` and `Accept: text/x-vite-ping` (live reload must not keep a forgotten tab's preview awake). Requests the runner's backend proxy forwards to a shared backend count as visits of that backend. The idle clock starts when the task becomes ready or wakes.
- **Sleep:** a task in `ready` with no visit for its idle time, no queued or running message, no push and no running Job: `Ensure(Spec{…, Asleep: true})`, keep its route with `proxy.Route.Asleep = true`, report `StateAsleep`. Waiting workspaces and tasks in other states never sleep.
- **While asleep** the proxy answers every request 503 without forwarding. A *wake request* — `GET`/`HEAD` with `Sec-Fetch-Mode: navigate` or without `Sec-Fetch-Mode`, and not a WebSocket upgrade — also wakes the task and gets the **waking page**: 503, `Retry-After: 3`, `Cache-Control: no-store`, `<meta http-equiv="refresh" content="3">`, title "Waking up", text "This preview was asleep and is starting again. This page reloads by itself." (same page style and CSP as today's pages, no script). Other requests get the plain page "This preview is asleep" and do not wake it, so a background tab's reconnect loop cannot keep it up. A backend-proxy request to a sleeping shared backend wakes it.
- **Wake:** also when the poll brings a queued message or a push for the task. `Ensure(Asleep: false)`; report `StateAsleep` with `Detail = runnerapi.WakingDetail` while services start, then `StateReady`. A runner restart keeps an asleep task asleep (`Task.State == asleep`) until a wake.
- **API:** stores `asleep` with `asleep_since`; a report of `asleep` → `ready` (or `asleep` with the waking detail) queues no PR comment job, and the comment's state for `asleep` is "live" (opening the link wakes it). After `runnerapi.AskDeleteAfter` (14 days) the detail says `ask_delete`; nothing is deleted automatically.
- Data containers (`NoCode` services: the task's own Postgres, Redis, MinIO) keep running while asleep, because their data lives in the pod. ponytail: they hold their memory while asleep; move their data onto the code volume if sleeping previews must free it.
- Asleep tasks still count toward the runner's and the workspace's memory limits in the API's claim (no overcommit). ponytail: a wake never waits for room; count asleep tasks at their data containers' share and let a wake wait if memory proves short (spec §12 "Sleeping previews free it first").

### 3.5 Project images (runner piece, design §7.5)

The "project image" is the kept result of `prepare` (the prepared archive of milestone 1b, keyed by `data.PrepareKey`; only base-branch tasks share one). New rules:

- **Rebuild by content** stays as built: a change in `prepare.watch` (or, without `watch`, any new commit) gives a new key and a new prepare.
- **Rebuild by age:** a shared archive older than `SHIPLOG_IMAGE_MAX_AGE` (default `168h`) is still given to the task that needs it at once, and that task's namespace also runs a refresh Job `prepare-<key12>-r` with the same image, commands and `prepare.secrets` (it is a base-branch task, so it may have them). Its upload replaces the cached archive atomically only when the upload check passes; on failure the old one stays and is tried again by the next task after one hour. One refresh per key at a time (the key's lock). Tasks already started keep what they unpacked.
- The runner reports each shared archive in `CacheReport.Images` (`Rebuilding` while a refresh runs).
- Building a project's own **Dockerfile** (BuildKit) is **not** in milestone 6 (§10): a project that needs other tools names its `image:`.

### 3.6 Bare repo cache (runner piece, design §7.5 "Cloning")

- One bare repo per project and repo on the runner: `<SHIPLOG_DATA_DIR>/repos/<project id>/<owner>__<name>.git`, total at most `SHIPLOG_REPO_CACHE_MIB` (default 4096; least recently used repo removed above it; part of the data volume's budget).
- Code for a task of kind `task` or `backend`, and a non-fork kind `pr`: `POST PathCloneToken` (§5.2), then `git fetch --depth=1 --no-tags <remote> <commit>` into the bare repo (only new objects travel), then `git archive --format=tar --prefix=<name>-<sha7>/ <commit> | gzip` written to the task's code archive path (the same file `PathCode` fills today, so everything after it is unchanged; `export-ignore`/`export-subst` apply as in GitHub's archive). Waiting workspaces also fetch `refs/heads/<base branch>` to learn its head (at most every 5 minutes per target).
- **Token handling:** the token lives in memory for one fetch; git gets it only through `GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_0=http.extraHeader`/`GIT_CONFIG_VALUE_0=Authorization: Basic …` in the child's environment, with `GIT_TERMINAL_PROMPT=0`, `GIT_CONFIG_NOSYSTEM=1`, a fresh empty `HOME`, `protocol.allow=never` with `protocol.https.allow=always`, and no hooks (bare repo, `core.hooksPath=/dev/null`). Never in argv, a file, a log, an event or a task container. Errors are redacted before they are reported.
- **Fallback:** `409 no_app`, a fetch failure or a fork PR → download `PathCode` as today, with an info event "Code downloaded from GitHub's archive (no repo cache: <reason>)". Fork PRs never touch the cache (security "caches are never shared … with fork PRs").
- The runner image gets `git`: `backend/Dockerfile`'s `runner` target moves from `distroless/static` to `alpine:3.22` with `git` and `ca-certificates`, still uid 65532, no shell use beyond `git`.

### 3.7 Waiting workspaces (runner + runtime pieces; API sends targets; design §7.1, §7.5)

- **Targets:** the poll answer's `Pool` (API, §5.1): projects of which this runner claimed a kind `task` task with an agent in the last 24 hours (as built: tasks created in the last 24 hours, there is no claim time column; `ponytail:` in `tasks/m6.go`), project not deleted, newest use first, at most `MaxPoolTargets`; `Settings` = `plan.Merge` of the built-ins and the project's default template (no task layer); `ApprovedConfigs` as for tasks.
- **Making one** (`SHIPLOG_POOL_SIZE` per target, default 1, 0 turns the pool off; `SHIPLOG_POOL_MAX` in all, default 4): only when the bare cache works for the repo, the preview.yml at the base head has an approved hash, the project image for that key exists when the config has `prepare` (a pool never runs `prepare`), and memory allows (below). `Spec{Pool: project, Namespace: runtime.PoolNamespace(instance), TaskID: "", CodeURL: the runner's pool code route, PreparedURL: the shared archive, CodeVersion: the head commit, Services: [the agent service only], Limits: from the target's settings}`. The agent service runs `sleep infinity` with only the `BaseURLEnv` values: **no secret, pass, key, login, data value or random value** (security §4). The pool `CodeURL` carries a route secret derived, like a task's, from the runner's in-memory route key, so only that workspace's pods can download its code; it is in no env or Secret. No data, no route, no Jobs.
- **Memory:** a pool workspace counts its agent pod's memory (`SHIPLOG_AGENT_MEMORY_MIB`) against `SHIPLOG_MAX_MEMORY_MIB`. The API is not told about pool memory, so it may hand out a task that fits only after the runner deletes workspaces, which it does before the task starts. One is made only when the runner's tasks plus the pool stay under it; before a claimed task would pass it, pool workspaces are deleted, oldest first ("the first thing removed when memory is short").
- **Taking one:** a newly claimed task whose own namespace does not exist yet and that has kind `task`, an agent, `Fork == false`, the target's project and repo, `Ref == BaseBranch`, `Settings.DiskMiB` equal to the workspace's, and `Task.Namespace == ""`, takes a ready workspace of the project:
  1. report `StateReport{State: preparing, Namespace: <ns>}` (the API stores it, §5.3) and record the `namespace` resource with that name in the ledger (`created`), **before** anything else touches it;
  2. `Ensure` with `TaskID` set on the pool namespace: the runtime swaps `LabelPool` for `LabelTask` on the namespace and its objects, and the task's full Spec follows as usual (data, secrets, services, route) with `CodeVersion = Task.Commit`, so a workspace at an older commit refills its code in place;
  3. start a new pool workspace for the target in the background.
  Ever after, the runner uses `Task.Namespace` when set, `runtime.Namespace(instance, id)` otherwise (also after a restart).
- **Refresh:** a workspace whose commit is not the base head (checked at most every 5 minutes) or whose target left `Pool` is deleted and, if still wanted, made again.
- **Repair:** a namespace with `LabelPool` and this instance's labels that the runner does not hold in memory (a restart) is deleted at once: it holds no data, secret or work. This is the one exception to design §13 rule 6 and is written there. The runner reports its workspaces in `CacheReport.Pool`.
- A ready event names the path: "Ready in 41 s (waiting workspace; project image reused)" / "(new workspace; project image built)", so the speed goals of spec §15 can be measured from the timeline.

### 3.8 Template database copies (as built)

Built in milestones 1b and 3 (`data.Postgres.EnsureTask`: `CREATE DATABASE … TEMPLATE`, keyed by the hash of the migration and seed files): unchanged. A waiting workspace does not create a database (a login and password are task data); the copy is made when a task takes the workspace, in parallel with the agent (design §5 step 4b).

## 4. Settings and plan (API piece)

- `plan.Agents = ["claude", "codex"]`.
- `plan.Instance` gets `IdleMinutes int` (from `SHIPLOG_TASK_IDLE_MINUTES`, checked by `Instance.Check`: 5..1440); `BuiltIn` sets `Settings.IdleMinutes`; a layer may set `idle_minutes` (5..1440, field error `settings.idle_minutes` "Use 5 to 1440 minutes."); merge replaces; sources record it.
- `Settings` JSON (task detail, resolve, templates) gains `"idle_minutes": number`.

## 5. Runner protocol (`runnerapi`, committed; `Major` stays "1")

Only additions; an older runner or API ignores them.

### 5.1 Poll

- `PollRequest.Cache CacheReport` — checked with `ValidCacheReport` (400 otherwise), stored in `runners.cache`. A runner from before milestone 6 sends none: the API treats missing lists as empty; runners from milestone 6 on always send both lists.
- `PollResponse.Pool []PoolTarget` — never nil, at most `MaxPoolTargets` (§3.7).
- `Task.Namespace` — the stored `tasks.namespace`.
- `Task.State` may be `asleep`; `Task.Settings.IdleMinutes`.
- `AgentMessage.Handover` (§3.3).

### 5.2 `POST PathCloneToken` (`/api/runner/clone-token`)

Body `CloneTokenRequest {project, repo}`. 200 `CloneToken {token, expires_at, username, remote}`. 400 bad body; 404 unless the project belongs to a workspace this runner may serve and holds the repo; 409 code `no_app` (no GitHub App installation) or `app_permissions` (the installation refused). The API mints it with a new `gitprovider.Provider.CloneToken(ctx, repo) (PushToken-shaped token, error)` (GitHub: `ScopedToken` with `{"contents":"read"}`, this repo only), never logged or stored.

### 5.3 `StateReport`

- `State` may be `asleep` (from `ready`, or again with `WakingDetail`); `asleep` → `ready` is a wake.
- `Namespace` (omitempty): stored when `ValidNamespace`, the stored one is `''` or equal, and the task has not reported `starting` yet; else 400. It is never cleared.

## 6. Runtime (`runtime.go` committed; kubernetes implementation is the cluster piece)

- `Spec.Pool` / `Spec.TaskID`: exactly one set; `Namespace` must start with `sl-<instance>-` and be `Namespace(instance, TaskID)` **or** carry `LabelPool` (an existing pool namespace being taken) **or** be a new pool name. The validator in `kubernetes.validate` changes accordingly.
- Labels: a pool namespace and its objects carry `LabelManagedBy`, `LabelInstance`, `LabelPool=<project id>` and never `LabelTask`. `Ensure` with `TaskID` on a namespace with `LabelPool` replaces `LabelPool` by `LabelTask` on the namespace first, then applies the task's objects (server-side apply re-labels them). The code PVC is created, not applied, so it is re-labelled with a merge patch of its labels only: the runner's Role has `patch` on persistentvolumeclaims and `admission.yaml` refuses any PVC update that changes its spec. A Deployment's selector cannot change after creation, so in pool-named namespaces it is `{managed-by, instance, service}` only, never `LabelTask` or `LabelPool`; task-named namespaces keep their selector. A Pool Spec may not carry Jobs. The admission policy (`deploy/runner/admission.yaml`) already limits the runner to `sl-<instance>-*`; it must also allow the label change (check `check-policy.sh`).
- `Spec.Asleep`: every Deployment of a service with `NoCode == false` gets `replicas: 0`; data containers, Services, the PVC, NetworkPolicies, quota and Jobs stay. `Status.Ready[name]` is false for scaled services and `Problems` is empty for them. `Asleep: false` restores `replicas: 1`. Asleep never deletes anything.
- `List` fills `Found.Pool` from `LabelPool`; `Found.TaskID` is `""` for pool namespaces.
- `runtime.PoolNamespace(instance)` names new pool namespaces (same length as a task's).
- Cluster tests (`//go:build cluster`, must compile): a pool namespace is taken by a task (labels swapped, Deployment and code volume kept with their UIDs, code refilled at a new version; the pod itself is replaced, because its template's labels and the agent's env change); asleep scales code services to zero and back with the volume's files intact; the admission policy allows the label swap and still refuses other namespaces.

## 7. User API

All under today's middleware (session or MCP token, CSRF, workspace). Errors use `httputil` shapes `{"error", "code"?, "fields"?}`. Other workspaces' tasks and projects answer 404 on every route.

| Method and path | Body | Answer |
|---|---|---|
| `POST /api/tasks/{id}/messages` | today's `{"body","model","key"}` plus `"agent"` | 201 message (§3.3); 409 `agent_busy`; 422 field `agent` "Choose claude or codex." |
| `GET /api/tasks/{id}/messages` | – | each message gains `"agent": string` |
| `POST /api/tasks/{id}/keep` | `{}` | 204: `asleep_since = now()`. 409 `not_asleep`. Who: whoever may delete the task. |
| `GET /api/projects/{slug}/preview-cache` | – | 200 `{"images":[{"runner":{"id","name"},"key","built_at","size_mib","rebuilding"}],"pool":[{"runner":{"id","name"},"commit","ready"}]}` from `runners.cache` of the runners the workspace may use, this project only; lists `[]`, never null. Any member who can see the project. |
| `POST /api/agent-keys` | `provider` may be `"codex"` | value: 20 to 300 printable characters without spaces (as for Claude), starting with `sk-` ("An OpenAI API key starts with sk-."); checked with the Codex agent's `Check` |
| `GET /api/tasks?agent=` | – | `agent` filter takes `claude`, `codex`, `none` ("Choose claude, codex or none.") |
| `GET /api/tasks?state=` | – | also `asleep` |

Task **Summary** gains `"asleep_since": string|null` (no `ask_delete`: the list row's 14-day marker is worked out from `asleep_since` and does not check delete rights; the banner and its buttons on the task page use Detail's `ask_delete`). Task **Detail** gains `"asleep_since": string|null`, `"ask_delete": bool` (asleep for at least 14 days and `can_delete`). `TaskAgent.needs_you` names the provider's key (§3.3). Settings everywhere gain `idle_minutes`. `POST /api/tasks/resolve` and templates accept `settings.idle_minutes` and `settings.agent = "codex"`.

MCP tools (`create_task`, `send_task_message`) accept `agent` (`claude`|`codex`) with the same rules.

## 8. Env vars

| Name | Side | Default | Meaning |
|---|---|---|---|
| `SHIPLOG_TASK_IDLE_MINUTES` | API | `30` | Built-in idle time before a preview sleeps; 5..1440 (startup error otherwise) |
| `SHIPLOG_POOL_SIZE` | runner | `1` | Waiting workspaces per pool target; `0` turns the pool off; at most 3 |
| `SHIPLOG_POOL_MAX` | runner | `4` | Waiting workspaces in all; 0..20 |
| `SHIPLOG_IMAGE_MAX_AGE` | runner | `168h` | Age after which a project image is rebuilt in the background; at least `1h` |
| `SHIPLOG_REPO_CACHE_MIB` | runner | `4096` | Budget of the bare repo cache; at least 256 |

Documented in `deploy/runner/runner.yaml` (comments) and `deploy/runner/README.md`. No new secret.

## 9. Screens (spec §10, design-language; 375 px, light and dark; loading, empty and error states)

- **Agent choice** wherever an agent is chosen (Start dialog settings, template editor, task settings): Claude Code, Codex. Start is disabled with "No Codex key. Add one in Settings → Coding agents." when a prompt is given and the chosen agent has no usable key (a preview without a prompt starts no agent).
- **Chat composer**: when the workspace has keys for both agents, an agent select beside the model; choosing the other agent shows the note "Codex starts a new session. It gets a summary of what happened so far." and sends `agent`; `agent_busy` shows its sentence. **Divider** in the chat between messages of different agents: "Switched to Codex".
- **Settings → Coding agents**: Add key asks for the provider (Anthropic for Claude Code, OpenAI for Codex) with the prefix hint; the list shows the provider of each key; usage unchanged.
- **States**: a dot and label "Asleep" in the tasks list, task header and filters (`state=asleep`); "Waking up" while `detail` is the waking detail. On the task page (it has no Preview tab), a card for an asleep task: "Asleep since 14:02. Opening the preview wakes it (about 30 seconds)." with **Open preview** (today's ticket flow, which wakes it).
- **14 days asleep** (`ask_delete`): banner on the task page and a marker on its row: "This preview has slept for 14 days. Delete it, or keep it." with **Delete** (today's delete, with the unpushed guard) and **Keep** (`POST …/keep`).
- **Task settings / details**: "Sleep after" (minutes, 5..1440) with its source.
- **Project → Preview**: section "Fast start": the project image per runner ("Built 2 days ago · 840 MiB", "Rebuilding" badge) and waiting workspaces ("1 ready at a1b2c3d"); empty: "No project image yet. The first task on <base branch> builds it."

## 10. Not in milestone 6

Building a project's own Dockerfile in the cluster (BuildKit); CLI subscription logins for Codex or Claude (security §5.3); model effort; a backend-only task type and the built-in templates "Backend change" and "Try two agents"; sleeping data containers; overcommitting memory with asleep tasks; Postgres 18 file cloning (the shared server is 17); moving a task between runners; the Docker runtime (milestone 7).

## 11. Tests that must exist (each piece, before ticking its boxes)

- runnerapi: validators (committed). runtime: `PoolNamespace` (committed).
- agents: `codingtest.Run` passes for Codex (and still for Claude); Codex Command (stdin note only without session, resume args, no prompt in argv); gateway: Bearer pass accepted only for its upstream and swapped for `Bearer <key>`, a Claude pass refused on `/v1/responses`, per-upstream headers, Responses usage from JSON and SSE.
- API DB tests (`TEST_DATABASE_URL`): Codex key create with prefix check (Fake agent `Check`); switch: busy 409, session cleared, key chosen for the new provider, handover built and bounded, `agent` on messages, poll carries `Handover`; asleep report sets and clears `asleep_since`, wake queues no comment, `ask_delete` after 14 days, `keep`; `Namespace` report stored once and refused after `starting`; clone token (Fake provider) 404 for another workspace's project and 409 `no_app`; poll `Pool` targets (only the last day's projects of this runner, approved configs, merged settings) and `Cache` stored and served by `preview-cache`; `idle_minutes` merge and bounds; another workspace's member gets 404 on every new route.
- Runner unit tests with the fake runtime: sleep after idle (not while a message, push or Job runs), wake by a navigation visit, a message, a backend-proxy request; live-reload requests neither count nor wake; restart keeps an asleep task asleep; pool made only without secrets (the Spec holds no secret, pass or data value), taken by a matching task (report with `Namespace` before `Ensure`), refused for forks, other refs and other disk sizes; pool deleted for memory before a task; repair deletes unknown pool namespaces and still only shows unknown task namespaces; image refresh by age keeps the old archive until the new one passes; bare cache fetch never puts the token in argv (fake git via `PATH`), falls back to `PathCode` on `no_app`; agent env holds every agent's base URL; switch resets the session.
- proxy: waking page (503, refresh, no script), visit rules, asleep non-navigation 503 without wake.
- Cluster (`//go:build cluster`, must compile): §6.
- Frontend: unit tests for the agent switch note and divider placement, the asleep labels and the 14-day banner rule, idle minutes validation; typecheck, lint.

## 12. Pieces

Files are owned by exactly one piece. A piece that needs a change in a file it does not own, or in a committed file of the table at the top, changes this contract first and says so in its report.

| Piece | Owns |
|---|---|
| `agents` | `backend/internal/coding/codex/**` (new), `backend/internal/coding/gateway/**`, `backend/internal/coding/agents/agents.go` (add Codex), `deploy/agent/Dockerfile`, `.github/workflows/ci.yml` (agent image comment only), `docs/tasks/{design,security,spec,config,roadmap}.md`, `docs/hosting.md` |
| `api` | `backend/internal/tasks/**`, `backend/internal/preview/plan/**`, `backend/internal/gitprovider/**`, `backend/internal/github/**`, `backend/internal/mcptools/**`, `backend/internal/config/**`, `backend/cmd/shiplog/**` |
| `cluster` | `backend/internal/preview/runtime/kubernetes/**`, `deploy/runner/{admission.yaml,rbac.yaml,check-policy.sh}` |
| `runner` | `backend/internal/preview/runner/**`, `backend/internal/preview/proxy/**`, `backend/internal/preview/data/**`, `backend/internal/preview/config/**`, `backend/cmd/shiplog-runner/**`, `deploy/runner/{runner.yaml,README.md,kustomization.yaml,namespace.yaml,ingress.example.yaml}`, `backend/Dockerfile` |
| `web` | `frontend/**` |
