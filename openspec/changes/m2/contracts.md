# Contracts for milestone 2 (Claude in the task)

Every piece of milestone 2 is built against this file, the 1b contract ([m1b/contracts.md](../m1b/contracts.md)) and the 1a contract ([run-project-preview/contracts.md](../run-project-preview/contracts.md)), which still hold where this file does not change them. Code that disagrees with this file is wrong; change this file first, in the same PR, and say why.

Already written and fixed (read them; do not change their meaning without changing this file):

| File | What |
|---|---|
| `backend/internal/store/migrations/012_coding_agents.sql` | `agent_keys`, `tasks.agent*`, `task_messages`, `task_agent_events`, `agent_usage`; the only schema change of M2 |
| `backend/internal/coding/coding.go` | `Agent`, `Upstream`, `Turn`, `Exec`, `Event`, `Usage`, `Kinds`, `Cut`, `Clip`, `CheckTurn`, `ValidModel`, `ValidSession`, `ErrKeyRefused` |
| `backend/internal/coding/claude/` | the Claude Code adapter (`New`, `Command`, `Parse`, `Check`, `Upstream`) and its recorded turn |
| `backend/internal/coding/codingtest/contract.go` | the contract test every `coding.Agent` passes (`claude_test.go` runs it) |
| `backend/internal/runnerapi/agent.go`, `protocol.go` | `Task.Agent`, `AgentTask`, `AgentKeyRef`, `AgentMessage`, `PathAgentKey`, `PathMessage`, `PathUsage`, `AgentKeyRequest/Response`, `AgentLimits`, `MessageReport`, `AgentEvent`, `UsageReport`, `UsageItem`, message states, reasons, bounds, `ValidMessageReport` |
| `backend/internal/preview/runtime/runtime.go` | `Runtime.Exec`, `Exec`, `Service.Port == 0`, `Service.PersistentHome` |
| `backend/internal/preview/runtime/kubernetes/exec.go`, `kubernetes.go` | `Exec` (WebSocket, SPDY fallback), `Settings.RESTConfig`, `Settings.GatewayPort`, `Settings.StorageClass` |
| `frontend/lib/types.ts` | `TaskDetail.agent`, `can_message`, `TaskAgent`, `TaskMessage`, `TaskAgentEvent`, `AgentKey`, `AgentKeyLimits`, `AgentKeyUsage` |

Rules for every piece: production quality (no TODO, stubs or dev bypasses; `ponytail:` comments for deliberate limits); wrapped errors; validation at boundaries; queries scoped to the workspace; lists keyset-paginated, bounded, `[]` never `null`; [security.md](../../../docs/tasks/security.md) is binding. Pieces do not edit `tasks.md`; the merge ticks boxes after the checks ran. Cluster tests go behind `//go:build cluster` and must pass `go vet -tags=cluster ./...`. Nothing touches a cluster, docker, GitHub or any remote machine.

**Base.** M2 is built on `feat/tasks-m2`, which has 1b merged (full `preview.yml`, prepare Jobs and prepared archives, shared Postgres and MinIO, project secrets with `taskState.hide`/`redact`). M2 reuses that code and does not change 1b behaviour except where this file says so (§7 code volume). Keep M2 runner and runtime code in new files where possible (`turns.go`, `volume.go`, …) so `runner.go`, `objects.go` and `kubernetes.go` change only at their hook points.

## 1. What M2 does

A member opens a task (a preview from 1a/1b) and types a prompt, either in the Start preview dialog or in the prompt box on the task page. The runner adds an **agent** container to the task's namespace (the agent image: the toolchain plus a pinned Claude Code CLI), sharing the code volume with the services. For each message the runner runs one `claude -p` process in that container, turns its stream-json lines into common events and reports them; the dashboard shows them live as a chat. Dev servers reload, so the preview shows the edit without a restart. The next message continues the same CLI session (`--resume`). **Stop** kills the turn at once and cancels its model access; files and session stay.

The model key never enters the container: the agent gets the runner's **gateway** address and a **pass** valid for that one turn, that task and that provider. The gateway swaps the pass for the real key, which the runner holds only in memory. Keys are added, paused, resumed, replaced, limited and deleted in **Settings → Coding agents**, with effect on the next request.

Not in M2: Codex, CLI subscription logins (`agent_credentials`), questions from the agent, switching agents, git commits or a changed-files list beyond `file_changed` events, pushing, PRs, MCP tools for tasks, an egress allow-list, the "services are starting" status file.

## 2. Tables (`012_coding_agents.sql`)

- `agent_keys`: `user_id NULL` = workspace key (managed by owners/admins, usable by every member's tasks), else personal (managed and usable only by that person). `value_enc` = base64 of `secrets.Vault.Encrypt(value)` (the vault `tasks.Service` holds). `version` starts at 1 and is bumped by replace and by any change of limits, models or projects. Limits NULL = none. `models '{}'` = any. `project_ids NULL` = every project of the workspace.
- `tasks.agent` (`''` or `'claude'`), `agent_key_id` (SET NULL on key delete), `agent_model` (task default, `''` = the CLI's), `agent_session` (last reported session id).
- `task_messages`: one row per message; `status` queued → running → done | failed; the API sets `stopped`. `reason` only with failed. `updated_at` is set on every change (the SSE stream reads it).
- `task_agent_events`: `UNIQUE (message_id, idx)`; inserted with `ON CONFLICT DO NOTHING`. `body` is the JSON of `coding.Event` (≤ 64 KiB).
- `agent_usage`: upsert on `(key_id, task_id, user_id, model, day)` adding the counts; `day = (now() AT TIME ZONE 'UTC')::date`; `user_id` = the message's `user_id`.

Every generation bump below follows the 1a rule: take `lockGenerations` first in the transaction, then `generation = nextval('task_generation_seq'), updated_at = now()` on the affected tasks that are not closed.

## 3. Coding agent (`internal/coding`)

`coding.Agent` (in `coding.go`): `Name`, `Upstream`, `Check(ctx, key)`, `Command(Turn) (Exec, error)`, `Parse(line) []Event`. A registry is a plain `map[string]coding.Agent` built in each `main` (`{"claude": claude.New("")}`); no global registration.

Claude (`coding/claude`, written):

- Command: `claude -p --output-format stream-json --verbose --permission-mode bypassPermissions [--model M] [--resume S] [--append-system-prompt NOTE]`, prompt on stdin, Env `DISABLE_AUTOUPDATER`, `DISABLE_TELEMETRY`, `DISABLE_ERROR_REPORTING`, `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` = `1`.
- Parse: `system/init` → `started`; assistant `text` → `message`, `thinking` → `thinking`, `tool_use` → `tool_started` (+ `file_changed` for Edit, MultiEdit, Write, NotebookEdit, path relative to `/code`); user `tool_result` → `tool_finished`; `result` → `turn_finished` (with usage and cost); anything else → one `raw`. Parse does not cut fields: the runner redacts first, then `Clip`s every field to 16 KiB (so no part of a secret survives a cut). `Cut` also removes NUL, which Postgres refuses.
- Check: `GET {base}/v1/models?limit=1` with `x-api-key`; 401/403 → `ErrKeyRefused`.
- Upstream: `https://api.anthropic.com`, header `x-api-key`, POST paths `/v1/messages` and `/v1/messages/count_tokens`, env `ANTHROPIC_BASE_URL` / `ANTHROPIC_API_KEY`.

Event kinds are closed (`coding.Kinds`): `started, message, thinking, tool_started, tool_finished, file_changed, turn_finished, error, raw`. Design §10.2 listed `question` and `usage`; they are left out until a CLI emits them (`turn_finished` carries usage). `started` is new: it carries the session id.

## 4. User API (session + CSRF, under `workspaces.Middleware`)

Error shapes, envelopes and pagination as in 1a. `{id}` is a UUID (else 404). "Can see the task" is 1a's `visibleTask`. **can_message** = the task's creator, or `cur.CanManage()`, and the task is visible.

### 4.1 Keys

A key is **usable by** user U in project P when: `provider` matches, `paused_at IS NULL`, (`user_id IS NULL` or `user_id = U`), and (`project_ids IS NULL` or P = ANY(`project_ids`)). A key is **visible** to U when `user_id IS NULL` or `user_id = U`. **can_manage** = workspace key and `cur.CanManage()`, or personal key and `user_id = U`.

| Method, path | Who | Body / answer |
|---|---|---|
| `GET /api/agent-keys?cursor=` | member | `{"items": AgentKey[], "next_cursor"}`, visible keys, newest first, ≤ 50 |
| `POST /api/agent-keys` | member; `scope:"workspace"` needs `CanManage` (403) | `{"name","provider":"claude","scope":"workspace"\|"personal","value","limits"?:AgentKeyLimits,"projects"?:string[]\|null}` → `201 AgentKey` |
| `PATCH /api/agent-keys/{id}` | can_manage (else 403; not visible → 404) | any of `{"name","paused":bool,"limits","projects"}` → `200 AgentKey` |
| `PUT /api/agent-keys/{id}/value` | can_manage | `{"value"}` → `200 AgentKey` |
| `DELETE /api/agent-keys/{id}` | can_manage | `204` |
| `GET /api/agent-keys/{id}/usage?cursor=` | can_manage | `{"items": AgentKeyUsage[], "next_cursor"}`, keyset over `(day DESC, id DESC)`, ≤ 50; `task` null when not visible to the caller |

Validation (422 with the field): `name` 1..100 characters after trim, unique per scope and owner (409 "A key with this name exists."); `value` 20..300 bytes, printable ASCII without spaces, for claude starting `sk-ant-`; `limits.task_tokens`, `day_tokens` 0 or 1..10^12; `requests_per_minute` 0..10000; `models` ≤ 20, unique, each `coding.ValidModel`; `projects` null or 1..100 slugs of projects the caller can see (unknown → 422 field `projects`). Unknown JSON fields → 400. At most 20 workspace keys per workspace and 20 personal keys per person (409).

POST and PUT value call `agents[provider].Check(ctx, value)` (10 s timeout) **before** the write: `ErrKeyRefused` → 422 field `value` "Anthropic refused this key."; any other error → 502 "Could not reach Anthropic to check the key. Try again." The value is never logged and never returned; `last4` = its last 4 characters.

Writes that change `paused`, `limits`, `projects` or the value bump `version` (except a pause/resume alone, which needs no refetch) and, in the same transaction, the generation of every not-closed task with `agent_key_id = id`. DELETE bumps those generations, then deletes the row (tasks get `agent_key_id NULL`).

`AgentKey.used_today` = sum of `input_tokens + output_tokens` of the key's `agent_usage` for today (UTC).

### 4.2 Tasks and messages

| Method, path | Who | Body / answer |
|---|---|---|
| `POST /api/tasks` | as 1a | gains optional `"prompt"` (1..`coding.MaxPrompt` bytes, UTF-8), `"model"` (`""` or ValidModel), `"key"` (key id or `""`). With a prompt, in the same transaction: `agent='claude'`, `agent_model=model`, key chosen (below), first `task_messages` row. |
| `GET /api/tasks/{id}` | as 1a | `TaskDetail` gains `agent` and `can_message` (below) |
| `GET /api/tasks/{id}/messages?cursor=` | can see | `{"items": TaskMessage[], "next_cursor"}` newest first, ≤ 50 |
| `POST /api/tasks/{id}/messages` | can_message (else 403) | `{"body","model"?,"key"?}` → `201 TaskMessage`. 409 "The task is being deleted." when `desired='deleted'` or closed; 409 "At most 20 messages can wait." at `MaxQueuedMessages` queued. Sets `agent='claude'` if `''`; `model` non-empty sets `agent_model`; key chosen (below). Bumps the task's generation. |
| `POST /api/tasks/{id}/stop` | can_message | `204`. Sets every queued and running message of the task to `stopped` (`finished_at`, `updated_at`), bumps the generation. Repeating is a 204. |
| `GET /api/tasks/{id}/events` | can see | SSE, below |

**Key choice** (create with prompt, and every message): the request's `key` if set (must be visible and usable by the caller in the task's project, else 422 field `key`); else the task's current key if usable by the caller; else the caller's oldest usable personal key; else the workspace's oldest usable workspace key; else `NULL` (the message waits and the task needs you). When the chosen key has `models` and the message's model is `""` and the task's `agent_model` is not in them, `agent_model` becomes `models[0]`.

```ts
// TaskDetail.agent (null when tasks.agent = '')
type TaskAgent = { provider: "claude"; model: string;
  key: { id; name; last4; scope: "workspace" | "personal" } | null;
  status: "idle" | "working" | "needs_you"; needs_you: string; has_session: boolean };
```

`status`, computed on read: `needs_you` when (a) the key is NULL ("Choose a Claude API key, or add one in Settings → Coding agents."), (b) it is paused ("The key <name> is paused."), (c) it is no longer usable for the project ("The key <name> is not allowed for this project."), or (d) the newest message is `failed` with reason `limit` ("<detail>") or `key` ("<detail>"); else `working` when a message is queued or running; else `idle`.

**SSE** `GET /api/tasks/{id}/events` (headers, ping every 20 s, write deadlines and no-transform exactly as `internal/agent/http.go` `events`):

- Start point: `Last-Event-ID` header (decimal event id) if valid; otherwise the events of the task's last 10 messages.
- `event: agent`, `id: <task_agent_events.id>`, `data: TaskAgentEvent` (`{id, message_id, at, ...coding.Event}`), in id order, in batches of ≤ 200.
- `event: message`, `data: TaskMessage`, for every message whose `updated_at` is later than the last one sent (all of the last 10 at start).
- The handler checks the database every second (ponytail: polling, LISTEN/NOTIFY when many streams are open), and sends `event: end` and returns when the task is closed. Each check re-verifies visibility (a removed member stops getting events).

## 5. Runner API (bare types, runner auth, 1a rules; task must be the caller's, else 404)

**Poll answer.** `Task.Agent` is set when `tasks.agent <> ''`: `provider`, `model` = `agent_model`, `session` = `agent_session`, `key` = `{id, version}` when `agent_key_id` is set, the key is not paused and usable by the task's creator in its project (ponytail: the creator stands in for "who sent the message" for usability), else null; `messages` = queued and running, oldest first, ≤ 21; a running message's `events` is one more than its highest stored event index (0 otherwise), where a re-run's events go on. Body strings are sent as stored. A task desired deleted has `agent.messages = []`.

**`POST PathAgentKey`** (`AgentKeyRequest` → `AgentKeyResponse`): 409 unless the task is desired running, not closed, `key_id` = its `agent_key_id`, the key is not paused, and it is usable by the task's creator in its project (the same rule as the poll answer). Answers the decrypted value, limits (`Models` never null), `used_by_task` and `used_today` (tokens). Never logged.

**`POST PathMessage`** (`MessageReport` → 204): `{message}` must be a message of this task (else 404). `ValidMessageReport` and the event checks (kind in `coding.Kinds`, `at` within 24 h of now, `index` ≥ 0, body ≤ `MaxAgentEventBytes`, no NUL in any event text or `detail`) else 400. The runner drops events a 4xx refused (other than 408/429) and still sends the status. One transaction:

1. Insert events (`ON CONFLICT DO NOTHING`).
2. `session` non-empty → `tasks.agent_session = session`.
3. Status: queued → running (sets `started_at`); running → done | failed and queued → failed (sets `finished_at`, `reason`, `detail` cut to 2000; queued → failed is §6 step 2, a key fetch refused before the turn ran). Any other transition, or a message already stopped, done or failed, ignores the status (still 204).
4. `updated_at = now()` on the message when anything changed. No generation bump (the runner caused it).

**`POST PathUsage`** (`UsageReport` → 204): 1..`MaxUsageItems`; counts ≥ 0; `model` ValidModel (else 400). Items whose `key_id` is not a key of the task's workspace or whose `message_id` is not a message of this task (deleted since the turn) are skipped; the rest are upsert-added into `agent_usage`.

The protocol stays major 1: only fields and routes are added and both sides ship together. The API's runner request body limit is 16 MiB, so a `MessageReport` of `MaxAgentEvents` events of `MaxAgentEventBytes` each (about 12.5 MiB) fits.

## 6. Runner (`preview/runner`, `coding/gateway`, `cmd/shiplog-runner`)

**New settings:**

| Variable | Meaning |
|---|---|
| `SHIPLOG_GATEWAY_ADDR` | default `:8083`, the model gateway, reached by task pods only |
| `SHIPLOG_AGENT_IMAGE` | default `ghcr.io/nayanjaiswal1/shiplog-agent:main` |
| `SHIPLOG_AGENT_MEMORY_MIB` | default 1536, counted in the task's memory |
| `SHIPLOG_TURN_TIMEOUT` | default `60m`, at most `4h` |
| `SHIPLOG_STORAGE_CLASS` | default `""` (cluster default), the code volume's class |

`kube.go` passes `GatewayPort` and `StorageClass` to `kubernetes.Settings`.

**Agent service.** When `Task.Agent` is set, `spec()` adds `runtime.Service{Name: "shiplog-agent", Image: SHIPLOG_AGENT_IMAGE, Run: "exec sleep infinity", Port: 0, PersistentHome: true, MemoryMiB: SHIPLOG_AGENT_MEMORY_MIB, Env: {ANTHROPIC_BASE_URL: <gateway base>}}` where the gateway base is `http://<SHIPLOG_RUNNER_SERVICE>.<SHIPLOG_RUNNER_NAMESPACE>.svc:<gateway port>`. A config with a service named `shiplog-agent` fails the task ("the service name shiplog-agent is reserved"). The agent's memory counts toward the 1a memory check. `Status.Ready["shiplog-agent"]` does not hold back `ready`: the preview is ready when its own services are. The agent service has `ReadySecs` 300: an agent not ready that long after the start (a missing image) fails the task like any late service.

**Turns** (new file; one goroutine per task with a running turn, outside the reconcile worker so reconcile never waits on a turn):

1. Start a turn when the task is desired running, its state is `starting` or `ready`, the agent service is ready, `Agent.Key` is set, no turn of the task runs, and a message is `queued` (or `running` after a runner restart: it is run again).
2. Key: if the cached key's `(id, version)` differs, `POST PathAgentKey`; a 409 reports the message failed, reason `key`, "The key was paused or removed."
3. Report `running`. Issue a pass (`gateway.Issue`). Build `Turn{Prompt: body, Session: Agent.Session, Model: message model or Agent.Model, Note}` with the note below, `agent.Command(turn)`.
4. `Runtime.Exec(ns, "shiplog-agent", Exec{Command: ["sh","-c", turnScript, "shiplog-turn", "env", "K=V"..., args...], Stdin: pass + "\n" + exec.Stdin})`, with

   ```sh
   IFS= read -r ANTHROPIC_API_KEY || exit 97   # the KeyEnv of the agent's Upstream
   export ANTHROPIC_API_KEY
   cd /code || exit 98
   exec "$@"
   ```

   so the pass is in the process environment only, never in argv, the Deployment or the exec URL.
5. Stdout is split into lines (≤ 16 MiB each; a longer line becomes one cut `raw`), each `Parse`d; events get `index` from the message's `events` (0 for a new one) and `at`, are **redacted** (before any cut; `hide` also registers each value's JSON-escaped forms, with and without HTML escaping, as tool input and raw blocks are JSON text) with the task's existing `taskState.redact` (1b): the runner calls `hide("agent pass", pass)` when it issues a pass and `hide("agent key", value)` when it fetches a key, so the pass, the key and the project's secret values all show as `[secret <name>]`; the same applies to `detail` and stderr, and sent in `MessageReport`s of ≤ `MaxAgentEvents`, at least every second while events arrive. `started.session` and `turn_finished.session` set the report's `session`. Stderr is kept (last 4 KiB, plus the longest secret's length so a secret cut at the start is dropped whole) and redacted for the failure detail.
6. End: exit 0 and a non-failed `turn_finished` → `done`; otherwise `failed` with reason `limit` when the gateway refused for a limit during the turn, `key` when upstream answered 401/403 or the key was dropped, else `""` with the turn_finished text or stderr tail. Revoke the pass. Flush usage.
7. **Stop.** When a poll answer no longer lists the running message (stopped, task deleted, key nil, or the task gone), or the turn passes `SHIPLOG_TURN_TIMEOUT`: revoke the pass first (in-flight requests are cancelled at once), cancel the exec stream, then `Exec(["sh","-c","kill -TERM -1; sleep 3; kill -KILL -1"])` in the agent container (PID 1 is `sleep`, so only turn processes die). A timeout reports `failed` "The turn ran longer than <timeout>." A stopped message gets no status report.
8. Messages are run strictly one at a time per task, oldest first. Task delete: stop the turn before `rt.Delete`.
9. A `MessageReport` bumps no generation, so the poll answer can lag behind the runner's own reports. The runner remembers, per task in memory, the messages it finished (never run twice) and the last session it reported (used for `--resume` before `Agent.Session`). A key id that changes during a turn does not stop it; the next turn fetches the new key.

Note (appended system prompt, exact text, values filled in):

```
You are working in /code, a checkout of <repo> at <ref> for shiplog task #<number>. The app's services run in other containers and reload when files change: <name> at http://<name>:<port>, ... The preview is at <preview url>. You cannot push or open pull requests; shiplog does that. Do not print secrets or environment values.
```

**Gateway** (`coding/gateway`, listener `SHIPLOG_GATEWAY_ADDR`, no write timeout, ReadHeaderTimeout 10 s):

- `Issue(taskID, messageID, key Key, up coding.Upstream) (pass string)`: pass = `slp_` + 32 random bytes base64url. `Revoke(pass)`; `RevokeTask(taskID)`. Revoking cancels the context of every in-flight request made with that pass. `SetKey(Key)` replaces a key's value and limits in memory; `ForgetKey(id)`.
- Request: the pass in `Upstream.KeyHeader` (constant-time map lookup by pass hash). Unknown or revoked → 401 `{"type":"error","error":{"type":"authentication_error","message":"shiplog: pass not valid"}}`. Only `POST` to `Upstream.Paths` (else 404); body ≤ 32 MiB; JSON with `model` in the key's `models` when set (else 403 with "shiplog: model not allowed by the key").
- Limits, checked before forwarding (429 with a `shiplog:` message naming the limit, and the turn is marked limit): requests per minute per key (sliding minute, per runner), task tokens (`used_by_task` + counted since), day tokens (`used_today` + counted since, resetting at UTC midnight).
- Forward to `Upstream.BaseURL` + path only (the query string is dropped, so the CLI's `?beta=true` is not forwarded; the `anthropic-beta` header is): copy `content-type`, `anthropic-version`, `anthropic-beta`, `accept`; set `KeyHeader` to the real key; drop every other request header (cookies, authorization, forwarding headers). Stream the response back with flushes; drop `set-cookie`.
- Usage: from the JSON response's `usage` or, for `text/event-stream`, from `message_start.message.usage` and the last `message_delta.usage`; input = `input_tokens + cache_creation_input_tokens + cache_read_input_tokens`, output = `output_tokens`. Counted per (key, message, model) and sent with `POST PathUsage` every 10 s and when a turn ends; a failed report is retried with the next one (counts kept in memory; ponytail: lost on a runner crash), except one the API refused for good (a 4xx other than 408/429), which is dropped.
- The real key value lives only in the gateway's memory; it is never logged, written or sent anywhere but upstream.

**Install:**

- `deploy/agent/Dockerfile`: `ARG BASE=ghcr.io/nayanjaiswal1/shiplog-toolchain:main`, `FROM ${BASE}`, `npm install -g @anthropic-ai/claude-code@<pinned exact version>` as root into `/usr/local`, then `USER 1000`. CI builds `ghcr.io/<owner>/shiplog-agent:{main,sha-…}` after the toolchain image (new matrix entry in `.github/workflows/ci.yml`).
- `deploy/runner/runner.yaml`: container port `gateway: 8083`, Service port 8083, and the existing task-ingress NetworkPolicy admits 8083 from namespaces labelled `app.kubernetes.io/managed-by=shiplog-runner` (as 8081). `README.md`: the gateway, the agent image, the new settings.

**Runner unit tests** (fake runtime with scripted Exec, fake API, `httptest` upstream): a turn reports running, events and done, and the next turn passes `--resume <session>`; the pass is on stdin and not in argv or Env; stop (message leaves the poll) revokes the pass before the kill exec and an in-flight gateway request is cut; key nil during a turn fails it with reason `key`; a paused key starts no turn; a model outside the key's list is refused; RPM and token limits give 429 and reason `limit`; usage from a streamed response is reported once; a replaced key (new version) is fetched again; redaction removes the pass and the key from events; a `shiplog-agent` service in the config fails the task.

## 7. Runtime (`preview/runtime/kubernetes`, `deploy/runner` RBAC and policy)

- **Code volume.** Each task namespace gets PVC `code` (ReadWriteOnce, `Settings.StorageClass` or default, request `Limits.DiskMiB / 2` MiB), labelled, created once by `Ensure` before the Deployments (Create, AlreadyExists ignored: a bound PVC's class and size cannot change, and the role has no patch, so a later Spec with other `Limits` keeps the first size while the quota follows the new `Limits`) and deleted with the namespace. ResourceQuota: `persistentvolumeclaims: 1` (was 0), `requests.storage: <DiskMiB/2>Mi`; the emptyDir limits share the other half. Every **service** pod with code (not `NoCode`) mounts it instead of the 1b per-pod `code` emptyDir, so services and the agent share files and stay on one node (local-path volumes bind to a node). **Jobs** (1b prepare/setup) are unchanged: they keep their own emptyDir, `codeScript` and `uploadScript`, and never mount the PVC.
- **Init container `code`** of a service pod mounts the PVC at `/vol` and, when the service has no `PersistentHome`, the `home` emptyDir at `/pack/home`; env `CODE_URL`, `PREPARED_URL` (1b, may be empty), `SERVICE`; it runs this fixed script (`volumeScript`, replacing `codeScript` for service pods only):

  ```sh
  set -eu
  prep() { # unpack the 1b prepared archive (top folders code/ and home/) into $1
    rm -rf "$1" && mkdir -p "$1" && wget -q -O - "$PREPARED_URL" | tar xzf - -C "$1"
  }
  mkdir -p /vol/home
  if [ ! -f /vol/.code-ready ]; then
    if mkdir /vol/.code-lock 2>/dev/null; then
      rm -rf /vol/code && mkdir /vol/code
      if [ -n "${PREPARED_URL:-}" ]; then
        prep /vol/.prep-code
        if [ -d /vol/.prep-code/code ]; then cp -a /vol/.prep-code/code/. /vol/code/; fi
        rm -rf /vol/.prep-code
      fi
      wget -q -O - "$CODE_URL" | tar xzf - --strip-components=1 -C /vol/code
      touch /vol/.code-ready && rmdir /vol/.code-lock
    else
      i=0; while [ ! -f /vol/.code-ready ]; do i=$((i+1)); if [ $i -gt 600 ]; then echo "code: another pod holds the lock for 10 minutes" >&2; exit 1; fi; sleep 1; done
    fi
  fi
  if [ "${PERSISTENT_HOME:-}" = 1 ]; then h="/vol/home/$SERVICE"; else h=/pack/home; fi
  mkdir -p "$h"
  if [ -n "${PREPARED_URL:-}" ] && [ ! -f "$h/.shiplog-home-ready" ]; then
    prep "/vol/.prep-$HOSTNAME"
    if [ -d "/vol/.prep-$HOSTNAME/home" ]; then cp -a "/vol/.prep-$HOSTNAME/home/." "$h/"; fi
    rm -rf "/vol/.prep-$HOSTNAME"
  fi
  touch "$h/.shiplog-home-ready"
  ```

  (`PERSISTENT_HOME=1` is set for a `PersistentHome` service. ponytail: a pod killed while holding the lock leaves it; delete the task to recover. Upgrade: lock with a timestamp.) Main containers mount PVC subPath `code` at `/code`; with `PersistentHome`, PVC subPath `home/<service>` at `/home/sl`, else the 1a `home` emptyDir. Code is downloaded once per task (a later generation with a new `CODE_URL` does not download again), so the agent's edits survive pod restarts and redeploys.
- **Port 0.** No Service object, no ports, no probes; `ReadySecs` is not required and `ReadyPath` must be empty; `PersistentHome` with `NoCode` is refused. A Service whose service moved to port 0 is pruned. `Status.Ready[name]` = a pod not being deleted whose `app` container is running and ready.
- **Network rule.** With `GatewayPort`, the task's `default` NetworkPolicy also allows egress to the runner pods on that TCP port (beside the code port).
- **Exec** (written): `pods/exec` in the task role.
- **RBAC** `deploy/runner/rbac.yaml`, ClusterRole `shiplog-runner-task`: `persistentvolumeclaims` get, list, create, delete; `pods/exec` create, get. Admission policy: allow PVCs in `sl-<instance>-` namespaces only, `spec.storageClassName` unchanged from the request (no rule on class); check `check-policy.sh` covers a PVC and an exec outside the prefix being refused.
- **Cluster tests** (`//go:build cluster`): two pods of a task see one file written by the other; a restart keeps `/code` edits and the persistent home; `Exec` returns stdout and exit codes and `kill -TERM -1` leaves PID 1 running; a pod in the task namespace reaches the runner's gateway port and not port 8082; the quota refuses a second PVC.

## 8. Dashboard (`frontend/`)

**Settings → Coding agents** (`/settings/coding-agents`, nav entry with the `Bot` icon after Tasks; the nav has no Runners entry):

- Two sections: **Workspace keys** (managed by owners and admins; members see them read-only) and **Your keys**. Each row: name, `…last4`, Paused badge, limits summary, projects ("All projects" or names), tokens today; actions for `can_manage`: Pause/Resume, Edit (name, limits, models, projects), Replace (value only), Usage, Delete (confirmation "Tasks using it will stop and ask for another key"; no API lists a key's tasks, so it names none).
- **Add key** dialog: name, scope (segmented, workspace only for owners/admins), value (password field, "Stored encrypted. Only the last 4 characters are shown again."), optional limits (tokens per task, per day, requests per minute, models as chips), projects (all, or a multi-select of visible projects). A 502 shows "Could not reach Anthropic" with retry.
- **Usage** (`/settings/coding-agents/[id]`; the key's name comes from the `GET /api/agent-keys` list, which holds every visible key since 20 + 20 ≤ 50): table day, task (link), person, model, requests, input, output; keyset "Load more"; empty state.
- Copy on the page: the agent gets a pass, never the key; stopping a task or pausing a key cuts it off at once.
- Server actions in `app/(app)/settings/coding-agents/actions.ts` validate ids before calling the API. kit's `apiAction` sends only GET, POST and DELETE, so PATCH and PUT go through `request.ts` (ponytail until kit supports them).

**Task page** (`/tasks/[id]`) and **Start preview**:

- Start preview dialog (Tasks page and project page; both load `GET /api/agent-keys`): optional "What should Claude do?" textarea (sends `prompt`); a key picker only when the user has more than one usable key.
- Task page gains a **Chat** panel beside or below the preview details (stacked at 375 px): messages oldest first, each user prompt followed by its events: `message` as text (markdown via the existing renderer if one exists, else pre-wrapped text), `thinking` and `raw` folded, `tool_started`/`tool_finished` paired by `tool_id` as one collapsible row (tool name, short input, output folded, red when failed), `file_changed` as path chips, `turn_finished` as a footer (tokens, cost), `error` in the destructive colour, `started` hidden. Status per message: queued, working (with a live indicator), done, failed (detail), stopped.
- Older messages loaded with "Show earlier messages" show their prompt and status only: the stream sends the events of the last 10 messages and no REST route lists a message's events.
- Live: `EventSource("/api/tasks/{id}/events")` (the Next rewrite proxies `/api`), reconnect with the browser's `Last-Event-ID`; a "Connection lost, reconnecting" line while it is down. Messages from the stream update in place by id.
- Prompt box: textarea, Ctrl/Cmd+Enter sends, disabled while sending and when `!can_message` or the task is deleting/closed; optional model field. **Stop** while `agent.status = working`. A `needs_you` banner with the reason and a link to Settings → Coding agents (or a key picker that sends the next message with `key`).
- Loading, empty ("Tell Claude what to change"), error states; 375 px, light and dark; keyboard reachable; live region for new agent messages.

## 9. Pieces (disjoint files; the files in the table at the top are fixed and owned by none)

| Piece | Owns |
|---|---|
| `api` | `backend/internal/tasks/**` (new files `agentkeys.go`, `messages.go`, `events.go`, `agentrunner.go` and their tests; hooks in `tasks.go`, `http.go`, `runners.go`), `backend/cmd/shiplog/**` (the `map[string]coding.Agent` registry wiring) |
| `runner` | `backend/internal/preview/runner/**`, `backend/internal/coding/gateway/**`, `backend/cmd/shiplog-runner/**`, `deploy/agent/**`, `deploy/runner/runner.yaml`, `deploy/runner/README.md`, `.github/workflows/ci.yml` |
| `runtime` | `backend/internal/preview/runtime/kubernetes/**` except `exec.go`, `deploy/runner/rbac.yaml`, `deploy/runner/admission.yaml`, `deploy/runner/check-policy.sh` |
| `web` | `frontend/app/(app)/settings/coding-agents/**`, `frontend/app/(app)/tasks/**`, `frontend/components/**` (nav entry in `nav-links.tsx`); not `frontend/lib/types.ts` |

## 10. Open after M2

Codex and CLI logins; questions from the agent; git commits per turn and a real changed-files view; usage limits shared across several runners (each runner counts on top of the API's number at key fetch); per-request source checks on the gateway (a pass works from any task pod that learns it); recording the real CLI output of the pinned version (`@anthropic-ai/claude-code@2.1.341`, owner to confirm) into `coding/claude/testdata`; key usability per message sender instead of the task's creator (an owner messaging someone else's task with the owner's personal key gets the key chosen but not handed out); the CI agent image build on pull requests from forks (no GHCR read access to the toolchain image); measuring whether one process per message feels fast enough (roadmap "Decides").
