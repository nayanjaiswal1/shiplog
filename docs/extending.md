# Extending shiplog

Two things are built to be added to: **coding agents** (today Claude Code and Codex) and **data
services** (today Postgres, Redis and MinIO). This page lists, from the code as it is, every place
a new one touches and the tests it must pass. Paths are relative to `backend/` unless they start
with `frontend/`, `deploy/` or `docs/`.

Read [CONTRIBUTING.md](../CONTRIBUTING.md) first, and [tasks/security.md](tasks/security.md):
both kinds of change touch what a task can reach, so a person reviews them.

## A coding agent

A coding agent is a CLI that runs inside the task's agent container, one process per message. The
runner starts it, reads its output line by line, and turns each line into common events that the
API stores and the task page shows. The model key never enters the container: the CLI talks to the
runner's gateway with a pass that is valid for one message.

### 1. The package: `internal/coding/<name>`

Copy the shape of `internal/coding/claude` or `internal/coding/codex`. The package exports a
`Name` constant (the provider name stored on tasks and keys) and `New(baseURL string)`, where
`""` means the provider's real API and tests pass a local server. The agent implements two
interfaces from `internal/coding`:

**`coding.Agent`** (`internal/coding/coding.go`)

| Method | What it must do |
|---|---|
| `Name()` | The provider name, such as `"claude"`. |
| `Upstream()` | The provider's API for the gateway: `BaseURL` (`https://`, the only host ever called), `KeyHeader` and `KeyPrefix` (where the key goes, such as `Authorization` and `"Bearer "`), `Paths` (the only POST paths the gateway forwards), `Headers` (request headers forwarded besides `Content-Type` and `Accept`, canonical form), `BaseURLEnv` and `KeyEnv` (the CLI's settings for another API address and the key), `BaseURLPath` (for a CLI whose base URL includes the API version, such as `/v1`). |
| `Check(ctx, key)` | Ask the provider whether the key works, with one cheap request. A 401 or 403 is `coding.ErrKeyRefused`; any other failure is a wrapped error that never contains the key. |
| `Command(turn)` | The process for one message: `Args`, non-secret `Env`, and `Stdin`. Call `coding.CheckTurn` first. The prompt goes on stdin, never in the arguments; continue `turn.Session` when it is set; never set `KeyEnv` (the runner puts the pass there). Append `turn.Note` to the CLI's system prompt. |
| `Parse(line)` | Turn one line of the CLI's output into `coding.Event`s of the closed list of kinds (`started`, `message`, `thinking`, `tool_started`, `tool_finished`, `file_changed`, `turn_finished`, `error`, `raw`). A line it does not know becomes exactly one whole `raw` event; it never fails and never cuts or redacts (the runner redacts, then calls `Clip`). |

**`coding.Completer`** (`internal/coding/complete.go`): `Complete(ctx, key, req)` sends one
request to `Upstream().BaseURL` and returns the text answer and its token counts. "Draft it for
me" uses it, from the API, without a container. It never retries and never logs the key or the
prompt; a refused key is `coding.ErrKeyRefused`.

### 2. Register it

| Where | Change |
|---|---|
| `internal/coding/agents/agents.go` | One line in `All()`. The API (key checks, drafts) and the runner (messages, gateway) both read this map. |
| `internal/preview/plan/plan.go` | Add the name to `Agents`, the agents a task may use. |
| `internal/tasks/agentkeys.go` | Its entry in `agentInfo`: label, company, key prefix, and the sentence for a task without a key. |
| `internal/tasks/draft.go` | The default draft model when a key has no model list (today only Claude has one). |
| `internal/store/migrations/` | A new migration that widens the `CHECK (provider IN (…))` and `CHECK (agent IN (…))` constraints (last set in `016_tasks_m6.sql` and `017_tasks_m7.sql`). Never edit an old migration. |
| `frontend/lib/types.ts`, `frontend/app/(app)/tasks/labels.ts` | `AgentProvider`, `AGENT_NAME` and `PROVIDER_LABEL`. |
| `deploy/agent/Dockerfile` | Install the CLI at a **pinned** version. The parser is written against that version. |

### 3. The gateway: `internal/coding/gateway`

The gateway needs no code per provider for forwarding: `Issue` binds each pass to the agent's
`Upstream`, so a pass works only in that provider's header and prefix, only on its `Paths`, and
only with its `Headers`. It does need to **count tokens**. `usageReader` in `gateway.go` reads
the usage from a JSON answer's `usage` object and from the stream events of Anthropic Messages
(`message_start`, `message_delta`) and OpenAI Responses (`response.*`). A provider that reports
usage in another shape needs a case there; without one, the gateway estimates from the request and
answer sizes and logs "answer without usage, estimated". Add a test next to
`TestResponsesJSONUsage` and `TestResponsesEndsAreCounted` in `gateway_test.go`.

### 4. Tests

- **The contract test.** `internal/coding/codingtest.Run` is the test every agent passes. Record
  one real turn of the pinned CLI that runs a tool, edits a file and finishes, save it as
  `testdata/turn.jsonl`, and call:

  ```go
  func TestContract(t *testing.T) {
      out, err := os.ReadFile("testdata/turn.jsonl")
      if err != nil {
          t.Fatal(err)
      }
      codingtest.Run(t, func(base string) coding.Agent { return New(base) }, codingtest.Recording{
          Output: out, Session: "<the session id in the recording>", EditedPath: "<the file it changed>",
      })
  }
  ```

  It checks the upstream is complete, the prompt goes on stdin and never in the arguments, the
  session is continued, bad turns are refused, the recording gives every required event kind
  (first `started` with the session, last `turn_finished` with usage, a `file_changed` for the
  edited file), unknown lines become one whole `raw` event, and `Check` tells a refused key from a
  provider failure. Say in a `ponytail:` comment which CLI version the recording comes from.
- **`Complete`:** against a local server, the exact request it sends, the text and token counts it
  returns, a refused key (401, 403) and a provider error whose message never holds the key, as in
  `TestComplete` and `TestCompleteErrors` (`internal/coding/claude/complete_test.go`).
- **Parser edge cases** the recording does not cover (a failed turn, a tool error), as in
  `TestFailedResult` and the Codex `TestParse`.

Run `go test ./internal/coding/... ./internal/tasks/...` from `backend/`; the `tasks` tests need
`TEST_DATABASE_URL`.

## A data service

A data service gives each task its own copy of some data: a database, a cache, a bucket. The
project asks for it under `data:` in `.shiplog/preview.yml`, and its services read the
connection through `${<service>.*}` values. For each task the plan picks where it lives: on a
**shared** server the runner manages (Postgres and MinIO, from `deploy/data`), or in a **container**
inside the task's own namespace (any of the three; Redis is always a container today).

### 1. Config: `internal/preview/config`

| File | Change |
|---|---|
| `types.go` | A field in `Data` (nil means the config does not ask for it), a type for its keys, and a `…Values` type for the `${…}` values with a field in `Values`. These types are part of the milestone 1b contract ([openspec/changes/m1b/contracts.md](../openspec/changes/m1b/contracts.md)): change that file first. |
| `config.go`, `data()` | Parse its keys. Every unknown key is an error with its line; a key planned but not built is refused with `"%q is not supported yet"`, never ignored. Paths go through `repoPath`/`cleanDir` (no `..`, no absolute paths). |
| `config.go`, `resolve()` | Its `${<service>.*}` names, next to `postgresValue`, `redisValue` and `minioValue`. A value whose block is missing from `data:` is an error at parse time (`references` checks every `${…}` before anything runs). |
| `config_test.go` | A valid block, each refused key and value with its line number, and each `${…}` name with and without the block. |

Then document the keys and values in [tasks/config.md](tasks/config.md).

### 2. Where it runs: `internal/preview/plan`

`Data` in `plan.go` decides, per task, between `runnerapi.ModeShared` and `ModeContainer` and
gives a reason the task page shows ("version 17 available", "this runner has no shared MinIO").
Add the service to `runnerapi.Choice*` (`internal/runnerapi/m3.go`) and to the task setting
`data.<service>` (`auto`, `container`, and `shared` when a shared server exists). This is a runner
protocol change: the runner and the API must agree on it, so the contract of the milestone changes
first. Test each choice and reason in `plan_test.go`.

### 3. The shared server: `internal/preview/data`

Only when the service can live on a shared server. Add an interface next to `Postgres` and
`MinIO` in `data.go`, and an implementation in its own file (`postgres.go`, `minio.go`). The rules
the existing ones follow:

- The runner is the server's administrator. Every method is safe to repeat, and "already gone"
  is success.
- Every name carries the runner's instance and the task id (`TaskDatabase`, `TaskBucket`,
  `TaskAccessKey`), so `List` can return what belongs to this instance, and the runner deletes only
  what has both a task record and its mark.
- Each task gets its own login, allowed only its own database or bucket, with a password derived
  for the task (`runnerapi.Derive`), never a shared one.
- `Check` runs at runner start, after the isolation check, and refuses a server it cannot manage
  safely.
- Templates (Postgres) are keyed by `TemplateKey` over everything that changes them, and shared
  only on the base branch (`Shared`).

Wire it in `cmd/shiplog-runner/main.go` (`dataServers`, with its settings) and add the server to
`deploy/data`.

### 4. The container and the steps: `internal/preview/runner`

- `containers.go`, `dataContainers`: the task's own container, with a pinned image, a port, a
  memory size and a ready time. Its admin password is derived for the task and hidden from logs
  (`ts.hide`). A wrapper like `inTaskPG` gives services the address they reach it at inside the
  namespace.
- `steps.go`: fill the service's `config.Values` before services start, and run its setup step
  (as `ensureDatabase`, `template` and `minio` do), reporting a step the task page shows.
- `runner.go`: add its memory to the task's total, as Redis does.
- Cleanup: `repairData` in `runner.go` calls each server's `List` and reports, by kind, the data
  of tasks the API no longer lists, so it can be deleted. Add the new kind there. Data containers
  go with the namespace and need nothing more.

### 5. Tests

| Test | Kind | Example |
|---|---|---|
| Names, keys and template ageing | unit | `TestNames`, `TestKeysChangeWithInputs`, `TestTemplateStale` in `data_test.go` |
| Input checks of the implementation | unit | `TestValidNames`, `TestBucketPolicy`, `TestNewMinIOValidates` |
| The whole task lifecycle on a real server: create, copy, the task login reaches only its own data, delete, `List` | db (`TEST_DATABASE_URL`) or cluster (`//go:build cluster`) | `TestPostgresTaskLifecycle` in `postgres_test.go`, `TestMinIOTaskLogins` in `minio_cluster_test.go` |
| Plan choices and reasons | unit | `plan_test.go` |
| Config keys and values | unit | `config_test.go` |

A cluster test must compile everywhere: run `go vet -tags=cluster ./...` from `backend/`. CI runs
the cluster tests of `./internal/preview/...` in a k3s cluster.
