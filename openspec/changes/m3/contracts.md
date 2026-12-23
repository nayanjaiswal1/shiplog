# Contracts for milestone 3 (many tasks and data choices)

Every piece of milestone 3 is built against this file and the earlier contracts ([1a](../run-project-preview/contracts.md), [1b](../m1b/contracts.md), [2](../m2/contracts.md)), which still hold where this file does not change them. Code that disagrees with this file is wrong; change this file first, in the same PR, and say why.

Already written, tested and fixed (read them; do not change their meaning without changing this file):

| File | What |
|---|---|
| `backend/internal/store/migrations/013_tasks_m3.sql` | `tasks.kind/settings/sources/type/memory_mib/choices/disk_used_mib/backend_task_id`, `task_resources`, `task_limits`, `runners.max_memory_mib/task_memory_mib/servers/leftovers`; the only schema change of M3 |
| `backend/internal/runnerapi/m3.go` | `PathResources`, `PathGrow`, `KindTask/KindBackend`, `TypeFull/TypeUI`, `Data*`, `Settings`, `DataSettings`, `Choice`, `Choice*`, `Mode*`, `MaxChoices`, `Servers`, `Leftover`, `MaxLeftovers`, `Resource*`, `FailedAttempts`, `Resource`, `ResourcesReport`, `MaxResources`, `GrowRequest` |
| `backend/internal/runnerapi/protocol.go` | added `PollRequest.MaxMemoryMiB/TaskMemoryMiB/Servers/Leftovers`, `Task.Kind/Settings/BackendID`, `StateReport.Choices/DiskUsedMiB` |
| `backend/internal/preview/plan/plan.go` (+ test) | `Instance`, `Partial`, `PartialData`, `Layer`, `FieldError`, `ParseLayer`, `Sources`, `Source*`, `BuiltIn`, `Merge`, `InUI`, `Split`, `Data` |
| `backend/internal/preview/config/` | `Config.Types` (`types.ui` parsed and checked), `Values.ServiceURLs` (replaces `${services.<name>.url}`), `Service.Refs` |

Rules for every piece: production quality (no TODO, stubs or dev bypasses; `ponytail:` comments for deliberate limits with ceiling and upgrade path); wrapped errors; validation at boundaries; every query scoped to the workspace; lists keyset-paginated, bounded, `[]` never `null`; [security.md](../../../docs/tasks/security.md) is binding (keys never in task containers, gateway pass per turn, no GitHub token in workspaces, config approval). Pieces do not edit `tasks.md`; the merge ticks boxes after the checks ran. Cluster tests go behind `//go:build cluster` and must pass `go vet -tags=cluster ./...`. Nothing touches a cluster, docker, GitHub or any remote machine. Each piece runs `gofmt -l`, `go build ./...`, `go vet ./...`, `go vet -tags=cluster ./...` and its tests (DB tests with `TEST_DATABASE_URL=postgres://shiplog:shiplog@127.0.0.1:55432/shiplog?sslmode=disable`) before it reports done.

**Base.** `feat/tasks-m3`, branched from `feat/tasks-m2`. Runner M3 code goes in new files where it can (`ledger.go`, `backendproxy.go`, `containers.go`, `uitasks.go`, `disk.go`), so `runner.go`, `steps.go` and `turns.go` change only at hook points.

## 1. What M3 does

A member starts a task with settings: **type** (full stack or UI only), a **data choice** per service (automatic, shared server, new container), extra **env** values, **memory** and **disk**. `plan.Merge` gives the final settings and the source of each field (built-in, task, ceiling; project and template layers arrive in M4). `POST /api/tasks/resolve` shows final settings, sources and "what will be created" before start. The runner reads the config at the task's commit, runs `plan.Data` with its own servers and reports the choices; that report is the truth shown on the task.

A **UI-only** task runs only its UI services (dir inside `types.ui`) and the agent. Its backend services are those of the project repo's **shared backend**: a task of kind `backend` on the repo's default branch, with its own data, created by the API with the first UI-only task and deleted when the last one leaves. The UI task's services reach it through the runner's code port, never by joining its network. When the agent changes a file outside `types.ui`, the runner stops routing that task to the shared backend at once and asks the API to make it full stack; the next pass creates its data and backend and points the frontend at them. The shared backend never runs a task's code.

The runner keeps a **cleanup ledger**: every namespace, database, bucket and MinIO login of a task is recorded `creating` (in a local file, then with the API) before it is made, `created` after, `deleting`/`deleted` as it goes, with failed attempts and the last error. The task page shows the ledger; entries with `attempts >= 5` are shown as stuck with their exact name. Things with the runner's mark that no listed task explains are **leftovers**: reported on every poll, shown on Settings → Runners, never deleted.

**Limits**: the runner's total and per-task memory, the workspace's and each person's running tasks and memory, and each person's queued tasks. The claim picks, in one transaction, the task of the person with the least memory in use, oldest first, and claims a UI task's shared backend with it.

## 2. Tables (`013_tasks_m3.sql`)

- `tasks.settings` is `runnerapi.Settings` as JSON (always all fields; `env` an object), `tasks.sources` is `plan.Sources`. The column default (built-in with 4096/10240) only fills old rows: **the API writes the merged settings on every insert.** `type` and `memory_mib` are generated from `settings`; filter and sum on them, never write them.
- `tasks.kind`: `task` or `backend`. A backend has `created_by NULL`, `backend_task_id NULL`, type `full`, title `Shared backend`, `ref` = the repo's default branch, `commit_sha` = its head when created, no agent, no idempotency key, a normal `preview_host` and `preview_key_enc` (the key derives its data passwords; no public link). At most one per `(project_id, repo)` with `desired = 'running'` (unique index).
- `tasks.backend_task_id`: set only on UI-only tasks (`type = 'ui'`, check constraint), cleared when the task grows.
- `tasks.choices`: the last `StateReport.Choices`; `[]` until the runner planned. `tasks.disk_used_mib`: last `StateReport.DiskUsedMiB`.
- `task_resources`: upsert on `(task_id, kind, name)` with `updated_at = Resource.At`, only when the stored `updated_at <= Resource.At` (a replayed older entry never wins).
- `task_limits`: see §5.4 for the meaning of each row and NULL.
- `runners.servers` (`runnerapi.Servers`), `runners.leftovers` (`[]runnerapi.Leftover`), `max_memory_mib`, `task_memory_mib`: written by every poll.

Generation bumps follow the 1a rule: `lockGenerations` first in the transaction, then `generation = nextval('task_generation_seq'), updated_at = now()` on the affected open tasks.

## 3. Settings and plan (`internal/preview/plan`, written)

- `plan.Instance` comes from the API's environment (§9). `Instance.Check()` runs at start; a bad value stops the API.
- **Merge**: `plan.Merge(inst, layers...)` over `BuiltIn(inst)`. M3 passes one layer, `{Source: SourceTask, Partial: <request settings>}`. Unknown JSON fields are refused by `ParseLayer`. Errors are `*plan.FieldError`; the API answers 422 with `{fields: {<Field>: <Message>}}`.
- Allowed values: type `full|ui`; data postgres and minio `auto|shared|container`, redis `auto|container`; env ≤ 50 names (`^[A-Za-z_][A-Za-z0-9_]{0,99}$`, no `SHIPLOG_` prefix, values ≤ 4096 bytes, no NUL; all env together ≤ 32 KiB as JSON (`plan.MaxEnvBytes`, so the merged settings fit the 64 KiB `tasks.settings` check), 422 on `settings.env`); memory ≥ 256 MiB, disk ≥ 1024 MiB, both cut to the ceiling with source `ceiling`.
- **Split** (UI-only): needs `types.ui`; a service is UI when its `dir` is inside a `types.ui` path (root dir never is); the public service must be UI; a UI service must not use `${postgres.*}`, `${redis.*}`, `${minio.*}`.
- **Data**: order backend, postgres, redis, minio. Full stack: backend `own`; Postgres `shared` unless no shared server, other major, or a missing extension (then `container`, the reason says which), `container` when asked, a `*FieldError` when `shared` is asked and impossible; Redis always `container` (no shared Redis in M3); MinIO `shared` when the runner has one, else `container`, `container` when asked. UI-only: backend `shared`, each data service `backend`; any data choice other than `auto` is a `*FieldError`. A data container is a service named `postgres` or `minio`; a config service of that name is a `*FieldError`. `Servers.PostgresExtensions` must be sorted.
- `InUI(cfg, path)`: path relative to the repo root.

## 4. Runner protocol (`runnerapi`, written; major stays `1`)

All additions are JSON fields or routes; the API and the runner ship together.

### 4.1 Poll

`PollRequest` adds `max_memory_mib` (runner env `SHIPLOG_MAX_MEMORY_MIB`, 0 = no memory limit), `task_memory_mib` (`SHIPLOG_TASK_MEMORY_MIB`, already the per-task limit), `servers` (from the data checks: `postgres_major` from `Check`, `postgres_extensions` from the new `data.Postgres.Extensions`, `minio` true when the shared MinIO check passed; `[]` and 0/false otherwise) and `leftovers` (the last repair pass's list, never null). The API validates: memory values ≥ 0 and ≤ 16777216; `postgres_major` 0 or 9..99; ≤ 200 extensions each `^[a-z0-9_]{1,63}$`; ≤ `MaxLeftovers` leftovers with a known kind, name 1..200 valid UTF-8, `task_id` "" or a UUID. A bad field is 400 like the existing checks.

`Task` adds `kind`, `settings` (always complete) and `backend_id` (UI-only tasks; the backend task is always in the same answer because §5.5 claims them together).

### 4.2 State report

`StateReport` adds `choices` (nil = unchanged; ≤ `MaxChoices`; each with a known service and mode and a reason of 1..300 characters) and `disk_used_mib` (nil = unchanged; ≥ 0). The API stores them with the state. A report may repeat the current state and detail only to send these fields; the API then adds no timeline event unless `events` has one.

### 4.3 `POST /api/runner/tasks/{id}/resources` → 204

Body `ResourcesReport`. 400 when empty or more than `MaxResources`, an unknown kind or state, a name not 1..200 characters of valid UTF-8, negative attempts, or a zero `at` or one more than 5 minutes ahead of the API's clock. `error` is cut to 2000 bytes on a rune boundary, NUL removed. 404 unless the task's `runner_id` is the caller (closed tasks of the caller are accepted: a ledger flush may arrive after `closed`). Upsert as in §2.

### 4.4 `POST /api/runner/tasks/{id}/grow` → 204

Body `GrowRequest` (`path` 1..1000 characters). 404 unless the task is the caller's and not closed. For a `ui` task: in one transaction with `lockGenerations`, set `settings.type = 'full'` (`jsonb_set`), `sources.type = 'agent'`, `backend_task_id = NULL`, bump the generation, add a timeline event (info) `Became full stack: the agent changed <path>`, and release the backend (§5.3). For a task already `full`: nothing, 204.

### 4.5 Backend route (runner only, on the code port)

`GET|POST|… <CodeBase>/backend/<ui task id>/<Derive(key, "backend")>/<service>/<rest>` is proxied by the runner to `rt.Address(<backend ns>, <service>, <port>)` with path `/<rest>` and the query unchanged; WebSockets pass (`httputil.ReverseProxy`). 404 when the task is not in the latest poll, is not UI-only, the secret is wrong (constant-time compare), or `<service>` is not a backend service of the backend task's config with a port. 503 with a plain-text reason while the backend is not ready or the task is growing. A UI-only task's `config.Values.ServiceURLs[<backend service>]` is `<CodeBase>/backend/<task id>/<Derive(key,"backend")>/<service>` (no trailing slash). No new port and no network-rule change: task pods already reach the code port.

ponytail: the backend URL carries a path prefix; an app that drops the path of its backend URL must use full stack. Upgrade: a per-task Service in the UI namespace pointing at the runner.

## 5. API (`internal/tasks`)

### 5.1 Create `POST /api/tasks`

Body adds `"settings": <Partial>` (optional). Order: validate as today and `plan.ParseLayer` + `plan.Merge` (422 on `FieldError`) → queue limit (§5.4; 409 `{code: "queue_full", message: "You have <n> tasks waiting. Wait for one to start, or delete one."}`) → GitHub ref (and, for `ui`, the head of the repo's default branch from `projects` `Repo.DefaultBranch`; 422 `fields.settings.type = "The repo's default branch is not known yet; sync the project first."` when empty) → one transaction (workspace lock as today) inserting the task with `kind 'task'`, `settings`, `sources` and, for `ui`, the backend from §5.2. The idempotency rule is unchanged.

### 5.2 Shared backend

In the create transaction, after the workspace lock: select the open backend for `(project_id, repo)` `FOR UPDATE`. None → insert one (§2). Found with the same commit as the default branch head → use it. Found with an older commit and no open users → set it `desired = 'deleted'` (closed at once when unclaimed, generation bump) and insert a new one. Found with an older commit and open users → use it.

ponytail: a shared backend with users is not updated to a newer base commit; a new one starts once its users are gone. Upgrade: update in place when no UI-only task is working (design §7.7).

Users of a backend = tasks with that `backend_task_id`, `state <> 'closed'`, `desired = 'running'`.

A backend has no creator, so its code download (`GET /api/runner/tasks/{id}/code`) reads GitHub as the creator of its oldest open user, which also works without a GitHub App installation (user-token mode). A backend runs no agent and has no public link: `Detail.can_message` is false and `preview_url` empty, `POST …/messages` and `…/stop` answer 409, `POST …/open` answers 409 `ErrNotReady`, and the task page shows no Open preview button.

### 5.3 Release and delete

`releaseBackend(tx, backendID)`: when it has no users left, set it `desired = 'deleted'` (closed at once when `runner_id IS NULL`) with a generation bump. Called after a UI task's `Delete` and after grow, in the same transaction. `DELETE /api/tasks/{id}` of a backend with users → 409 `{code: "backend_in_use", message: "UI-only tasks still use this backend. Delete them first."}`; only owners and admins may delete a backend (its `created_by` is NULL, so today's rule already gives that).

### 5.4 Limits

| Row | `max_running` | `max_memory_mib` | `max_queued` |
|---|---|---|---|
| workspace (`user_id NULL`) | claimed open tasks of the workspace, backends included | their memory | default per person |
| person | that person's claimed open tasks (backends never count for a person) | their memory | replaces the default |

NULL: no limit at that level; `max_queued` NULL everywhere → `SHIPLOG_TASK_MAX_QUEUED`. "Running" = `runner_id IS NOT NULL AND state <> 'closed'`; memory = `sum(memory_mib)` of those. "Queued" (for the create check) = the person's `kind = 'task'`, `state = 'queued'`, `desired = 'running'`, not claimed.

Routes (session or MCP token, CSRF; members read, owners and admins write):

- `GET /api/task-limits` → `{"workspace": Limits, "instance": {"default_memory_mib", "max_memory_mib", "default_disk_mib", "max_disk_mib", "max_queued"}, "usage": Usage, "mine": {"limits": Limits, "usage": Usage}, "can_edit": bool}` where `Limits = {"max_running": int|null, "max_memory_mib": int|null, "max_queued": int|null}` and `Usage = {"running": int, "memory_mib": int, "queued": int}`; `mine.limits` are the caller's effective limits (person row, else the workspace's `max_queued`, else the instance).
- `GET /api/task-limits/people?cursor=` → `{"items": [{"user": {"id", "login"}, "limits": Limits, "usage": Usage, "updated_at"}], "next_cursor"}`, keyset on `(updated_at, user_id)` newest first, page 50.
- `PUT /api/task-limits` body `{"user_id": "" | uuid, "max_running": int|null, "max_memory_mib": int|null, "max_queued": int|null}` → 204. `user_id` must be a member of the workspace (422 `fields.user_id`); ranges as the table checks (422).
- `DELETE /api/task-limits/people/{user_id}` → 204 (absent is fine).

### 5.5 Claim (fair turns, design §16.1)

`claim` in one transaction:

1. `UPDATE runners SET last_seen_at, version, preview_url, max_tasks, max_memory_mib, task_memory_mib, servers, leftovers WHERE id = runner` (row lock, as today).
2. `SELECT pg_advisory_xact_lock(hashtextextended('shiplog.claim:' || workspace_id, 0))`, so two runners of one workspace cannot pass a limit together.
3. Repeat, one task per round, until nothing fits:
   - candidates: `kind = 'task' AND runner_id IS NULL AND state = 'queued' AND desired = 'running'` in the runner's workspace; `memory_mib <= task_memory_mib` when that is > 0; with a backend, the backend is unclaimed or the caller's.
   - `n` = 1, plus 1 when its backend is unclaimed; `need` = its memory plus the unclaimed backend's.
   - fits when: runner open tasks + `n` ≤ `max_tasks`; `max_memory_mib` = 0 or runner memory in use + `need` ≤ it; workspace row and person row (`created_by`) limits as §5.4 (the person counts only the task itself).
   - order: workspace memory in use, the person's memory in use, `created_at`, `id`; `LIMIT 1 FOR UPDATE OF t SKIP LOCKED`.
   - assign the task, and its unclaimed backend, to the runner.
4. Close unclaimed deleted tasks (as today).

`claimQueued`'s cheap check stays. A task that never fits waits queued; its detail is not changed (the list shows it queued).

### 5.6 Reads

- `GET /api/tasks?project=<slug>&state=<state|open>&type=<full|ui|backend>&agent=<claude|none>&cursor=`: each optional, ANDed; `open` = `state <> 'closed'`; `type=backend` = `kind = 'backend'`, `full`/`ui` = `kind = 'task' AND type = …`; `agent=none` = `agent = ''`. Unknown value → 422 `fields.<name>`. Keyset unchanged.
- `Summary` adds `kind`, `type`, `agent` (`""` or provider), `memory_mib`. `Detail` embeds `Summary` and keeps its milestone 2 `agent` object, which shadows this string in the detail JSON; the string appears only in list items (TypeScript: `TaskDetail extends Omit<TaskSummary, "agent">`).
- `Detail` adds `settings`, `sources`, `choices` (`[]` until planned), `resources` (all ledger rows, kind then name: `{"kind","name","state","shared","attempts","error","updated_at","stuck"}`, `stuck = attempts >= runnerapi.FailedAttempts`), `backend` (`{"id","number","state"}` for a UI-only task, else null), `ui_tasks` (users of a backend, else 0), `disk_used_mib`.
- `POST /api/tasks/resolve`: body `{"project","repo","ref","settings"}` validated like create. Response `{"settings", "sources", "choices": [], "config": {"found": bool, "sha256": "", "approved": bool}, "problems": []}`. It merges (422 on `FieldError`), reads `.shiplog/preview.yml` at the ref from GitHub (new `github.Client.FileAt(ctx, repo, ref, path string, max int64) ([]byte, error)`, raw contents API, `ErrNotFound` when absent, refuses more than `max` bytes), parses it, and runs `plan.Data` with the `servers` of the workspace's most recently seen runner. A missing or invalid config, no runner, or a `plan.Data` error is a sentence in `problems`, not an error status. ponytail: with several runners, resolve uses the latest-seen runner's servers; the claiming runner's report is the truth.
- `GET /api/runners` items add `max_memory_mib`, `task_memory_mib`, `memory_in_use_mib`, `servers`, `leftovers`.

### 5.7 Errors

`ErrQueueFull` 409 `queue_full`; `ErrBackendInUse` 409 `backend_in_use`; `*plan.FieldError` 422 fields. Existing specs stay.

## 6. Runner (`internal/preview/runner`, `internal/preview/data`, `cmd/shiplog-runner`, `deploy/runner`)

### 6.1 Plan and settings

After approval, for each generation: `plan.Data(cfg, t.Settings, r.servers())`; a `*FieldError` fails the task with its message. Report the choices once per generation (`StateReport.Choices`). `runtime.Limits.MemoryMiB = Settings.MemoryMiB`, `DiskMiB = Settings.DiskMiB`; the services' memory must fit `Settings.MemoryMiB` (replaces the check against `SHIPLOG_TASK_MEMORY_MIB`). `Settings.Env` is set on every config service after its own env (not on data containers or the agent).

### 6.2 Data containers

- Postgres container: service `postgres`, image `SHIPLOG_POSTGRES_IMAGE` with `{version}` replaced by `data.postgres.version` (default `postgres:{version}-bookworm`), `NoCode`, port 5432, 512 MiB, run `exec docker-entrypoint.sh postgres -c listen_addresses='*'` with `PGDATA=/tmp/pgdata`, `POSTGRES_PASSWORD = Derive(key, "postgres-admin")` (the image supports an arbitrary uid with a writable `PGDATA`). Once ready, the runner opens `data.NewPostgres(ctx, <admin URL at rt.Address(ns, "postgres", 5432)>)` and runs the same template and task-database steps as for the shared server, with the template Job's and services' host `postgres:5432`. The template is the task's own (never shared) and is not dropped separately (it goes with the namespace). The pool is closed when the steps end.
- MinIO container: service `minio`, image `SHIPLOG_MINIO_IMAGE` (default `quay.io/minio/minio:RELEASE.2025-04-22T22-12-26Z`, the `deploy/data` pin), `NoCode`, port 9000, 256 MiB, run `exec minio server /tmp/minio --address :9000` with `MINIO_ROOT_USER = "slroot"`, `MINIO_ROOT_PASSWORD = Derive(key, "minio-admin")[:40]`; then `data.NewMinIO(rt.Address(ns, "minio", 9000), …)` and the same `EnsureTask` and seed steps; services get endpoint `minio:9000`.
- Container data is not in the ledger: it goes with the namespace. Their memory counts toward the task's.
- `data.Postgres` gains `Extensions(ctx) ([]string, error)` (`SELECT name FROM pg_available_extensions ORDER BY name`); every implementation and fake implements it.

### 6.3 Shared backend and UI-only tasks

- Kind `backend`: run `plan.Split` on its config (a failure fails it with the message); its services are the backend services, its data as `plan.Data` with its settings (full); no agent, no public route; `ready` when those services are ready. A backend with no backend services and no data is ready at once.
- Type `ui`: wait in `starting` with detail `Waiting for the shared backend (#<number>)` until the `backend_id` task is `ready`; then run `plan.Split` on the task's own config, run its UI services plus the agent, no data steps, with `ServiceURLs` for its backend services per §4.5; the public route as today.
- Grow: in turns, a `file_changed` event of a `ui` task whose path is inside `/code` and, relative to it, not `plan.InUI`: pause the task's backend route at once (503), send `PathGrow` once (retry on passing errors), log it. The next poll's `settings.type = "full"` replans the task as full stack (data, own backend services, frontend env), and `Ensure` updates the pods.
- ponytail: growth is detected from `file_changed` events; a file changed by a shell command is not seen. The shared backend still never runs it (separate namespace and code); upgrade: compare the code volume against the archive at turn end.

### 6.4 Cleanup ledger (design §13)

- `ledger.go`: the ledger lives in `<DataDir>/ledger.json`, rewritten atomically (temp file, fsync, rename) on every change, loaded at start. An entry is `{task_id, resource, reported}`.
- **Record before create.** Before creating a namespace (first `Ensure` of a task), a shared database (`EnsureTask` or the template copy), a bucket and a MinIO login: write `creating` to the file; after success `created`. Before deleting: `deleting`; after "gone" `deleted`. A failed step increments `attempts` and sets `error` (redacted, cut) and keeps the state; a success resets `attempts`.
- A flusher sends unreported entries per task (≤ `MaxResources` per request, oldest first) to `PathResources`, marking them reported; a 404 or another permanent refusal drops them; other errors retry with the existing back-off. Entries of a closed task are removed once all are reported and deleted.
- Delete order stays: route, turn, `rt.Delete` (stops pods), shared data (database, bucket, login), wait until the namespace is gone, then `closed`.
- After `FailedAttempts` failures the existing detail text names the exact resource.
- ponytail: `DataDir` is an emptyDir, so the local ledger survives a runner crash but not a deleted pod; then the API copy and the leftovers list (marks) cover it. Upgrade: a small PVC for `DataDir`.

### 6.5 Repair and leftovers

The repair pass (start and every 5 minutes) builds `[]runnerapi.Leftover` from what `rt.List`, `Postgres.List` and `MinIO.List` return that belongs to no task in the latest poll: namespaces (`TaskID` from the label), databases, buckets (`TaskID` from the hex) and MinIO logins (`TaskID` ""), sorted by kind and name, at most `MaxLeftovers`. Nothing is deleted. Every poll sends the last list (`[]` before the first pass). `/readyz` keeps showing it.

### 6.6 Disk checks

In the repair pass, for every task in `ready` that runs services: `rt.Exec` `du -sk /code` in its agent container, or in its first service when it has no agent; report `DiskUsedMiB` (MiB, rounded up). Above the code volume's size (`Settings.DiskMiB / 2`, the runtime's `claimMiB`): stop its running turn (as Stop does) and fail the task with `The task's files use <n> MiB, more than its <m> MiB code volume. Raise disk in its settings or delete files.` An `Exec` error is logged and skipped.

### 6.7 Environment (runner)

| Name | Default | Meaning |
|---|---|---|
| `SHIPLOG_MAX_MEMORY_MIB` | `0` | memory all tasks of this runner may use; 0 = only `SHIPLOG_MAX_TASKS` limits |
| `SHIPLOG_POSTGRES_IMAGE` | `postgres:{version}-bookworm` | Postgres container image; must contain `{version}` |
| `SHIPLOG_MINIO_IMAGE` | `quay.io/minio/minio:RELEASE.2025-04-22T22-12-26Z` | MinIO container image |

`deploy/runner` documents them in the ConfigMap comments and README.

## 7. Dashboard (`frontend`)

Follows `docs/design-language.md` and the `ui-design` skill; loading, empty and error states; 375 px; light and dark.

- **`/tasks`**: filter row (project, state incl. "Open", type: Full stack / UI only / Shared backend, agent: Claude / None) as a GET form kept in the URL; rows show a type label (`UI only`, `Shared backend`) and memory; the header line `<running> running · <memory GiB> of <limit GiB>` from `GET /api/task-limits` (`usage` vs `workspace.max_memory_mib`, "no limit" when null); managers see a warning banner when any runner has leftovers, linking to Settings → Runners; `queue_full` from create is shown as the form error.
- **Start preview** (`start-preview.tsx`): a collapsed **Settings** section: type (segmented, Full stack / UI only), data per service (Automatic / Shared server / New container; Redis: Automatic / New container; hidden for UI only), memory and disk (MiB inputs with the instance default as placeholder and the ceiling as max), extra env (name/value rows, add/remove, at most 50). **What will be created**: `POST /api/tasks/resolve` debounced (500 ms) on any change of project, repo, ref or settings; shows each setting with its source, each choice with its reason, `problems` as warnings, config found/approved. 422 field errors under the matching inputs.
- **Task page**: a **Details** section: settings with sources, choices with reasons, memory and disk used vs limit, the ledger table (kind, name, state, attempts; stuck rows marked with the error and the exact name), for a UI-only task a link to its shared backend, for a backend "Used by <n> UI-only tasks"; delete of a backend in use shows the `backend_in_use` message.
- **Settings → Runners**: per runner memory in use / limit, per-task memory, servers (Postgres major, extensions count, MinIO yes/no), and leftovers (kind, exact name, task id) under the sentence "shiplog never deletes these. Check each one and remove it by hand."
- **Settings → Task limits** (`/settings/limits`, new nav entry after Tasks, since Runners has no nav entry): workspace limits form, people list with usage and limits (add by member, edit, remove), read-only for members.
- `frontend/lib/types.ts` gets `TaskSettings`, `TaskChoice`, `TaskResource`, `TaskLimits`, `TaskUsage`, `TaskLimitsView`, `PersonLimits`, `RunnerServers`, `RunnerLeftover`, `ResolveResult`, and the added fields of `TaskSummary`, `TaskDetail` and `Runner`, exactly as §5.

## 8. Tests (each piece; only logic that can break)

- API (DB tests): settings saved and returned; 422 per bad setting; queue limit; backend created, reused, retired on a new base commit only without users, released on delete and grow; delete of a backend in use 409; claim order (person with less memory first, oldest first), runner memory and task memory, workspace and person limits, backend claimed with its UI task and never by another runner, two concurrent claims never pass a limit; resources upsert ignores older entries and other runners' tasks; grow idempotent; list filters and 422; limits routes roles and other-workspace isolation; resolve with a fake GitHub client (problems listed, no error).
- Runner: ledger file round trip and atomic rewrite; record-before-create order with a fake runtime that fails between steps (restart picks up `creating` and finishes or deletes); flusher drops on 404; backend route (secret, unknown service, paused 503, path and query, WebSocket upgrade passes); UI task waits for its backend; grow detection only outside `types.ui` and inside `/code`; data container choice wires the right host into services; disk check fails a task over its volume; leftovers listing; Servers report.
- Web: unit tests for the resolve/settings form state (request body built from the form, field errors mapped).

## 9. Environment (API)

| Name | Default | Meaning |
|---|---|---|
| `SHIPLOG_TASK_DEFAULT_MEMORY_MIB` | `4096` | `plan.Instance.MemoryMiB` |
| `SHIPLOG_TASK_MAX_MEMORY_MIB` | `8192` | memory ceiling of one task |
| `SHIPLOG_TASK_DEFAULT_DISK_MIB` | `10240` | `plan.Instance.DiskMiB` |
| `SHIPLOG_TASK_MAX_DISK_MIB` | `20480` | disk ceiling of one task |
| `SHIPLOG_TASK_MAX_QUEUED` | `20` | queued tasks per person when no limit row says otherwise |

`tasks.New` takes them as a `tasks.Options{Instance plan.Instance; MaxQueued int}` added after `agents`; `cmd/shiplog/app.go` passes them from `internal/config`.

## 10. Pieces

| Piece | Owns |
|---|---|
| `api` | `backend/internal/tasks/**`, `backend/internal/github/contents.go` (+ test), `backend/internal/config/config.go` (+ test), `backend/cmd/shiplog/app.go` |
| `runner` | `backend/internal/preview/runner/**`, `backend/internal/preview/data/**`, `backend/internal/preview/runtime/**` (only if a data container needs a runtime change), `backend/cmd/shiplog-runner/**`, `deploy/runner/**` |
| `web` | `frontend/app/(app)/tasks/**`, `frontend/app/(app)/settings/runners/**`, `frontend/app/(app)/settings/limits/**`, `frontend/components/nav-links.tsx`, `frontend/lib/types.ts` |

Shared files (the table at the top) belong to nobody: a piece that finds one wrong stops and reports it instead of editing it.
