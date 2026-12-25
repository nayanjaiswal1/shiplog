# Tasks: technical design

Status: draft, waiting for approval. Product side: [spec.md](spec.md). Shiplog today: [../design.md](../design.md).

Nothing here has been built or measured. Points marked **check** must be proved in the milestone named.

## 1. What changes in shiplog

| Today | With tasks |
|---|---|
| "Metadata only. Source code is never stored." | Still true for the server and its database, with one addition: chat events can quote code, so they are kept only as long as the task. Code itself lives on the runner's machine, in the task's volume. |
| "No model cost" | Still true for shiplog: the user's own key or login pays |
| GitHub App permissions are read-only | Tasks need write access to Contents and Pull requests (Deployments later). Existing installs must approve it. Without it, everything except pushing and PRs keeps working. |
| `opened` / `synchronize` PR webhooks change nothing (`ghsync/webhook.go`, `route()`) | They also create or update a preview |
| "Agent" means the browser agent (`internal/agent`, `/agent`) | Unchanged. New code says **coding agent** (`internal/coding`). |

## 2. Parts

```
 browser ──► web (Next.js) ──► API (shiplog serve) ──► Postgres (shiplog's own)
    │                                ▲
    │                                │ HTTPS, runner calls out with its own token
    │                                │
    └── preview links ─────► shiplog-runner ──► Kubernetes API (Docker: milestone 7)
                               │  proxy, model gateway, cleanup
                               │
                               ├─ namespace task 12: agent · frontend · backend · redis
                               ├─ namespace task 13: agent · frontend
                               ├─ namespace shared data: postgres · minio
                               └─ namespace shared backend, one for each project
```

| Part | Does | Never does |
|---|---|---|
| **web** | Screens | Talks to the runner directly |
| **API** | Tasks, templates, settings, events, GitHub calls; owns the database | Touches the cluster; runs repo code |
| **runner** | Containers, agents, data, proxy, cleanup | Accepts incoming control calls; talks to shiplog's database |

- The runner is a new program, `backend/cmd/shiplog-runner`, in the same Go module and release. It runs as one pod in the cluster it controls.
- It calls **out** to the API, so later machines or clusters need no open port.
- Only the runner may change the cluster. The public web app and API never can.
- The proxy is Go's standard `httputil.ReverseProxy` inside the runner, because it must know which previews sleep in order to wake them.

### Kubernetes first, Docker second

| | Kubernetes (first) | Docker (before the public release) |
|---|---|---|
| Why | Already running on the owner's server; limits, network rules and grouped delete are built in; grows to many machines | Most new users have Docker and no cluster |
| One task is | a namespace | a network plus labelled containers |
| Limits | `ResourceQuota`, `LimitRange` | set on each container |
| Network rules | `NetworkPolicy` | firewall rules or a filtering proxy |
| Many machines | the cluster places the pods | one runner for each machine |
| Stronger isolation | `RuntimeClass` (gVisor, Kata) | not planned |

**Preferred way for Docker users:** a small k3s inside Docker (milestone 7), so only the Kubernetes column is built. The Docker column is the fallback if that does not work well.

If both are ever built, they sit behind the same `Runtime` interface and pass the same contract test. Everything outside `runtime/` must not know which one is used.

### Why not something existing?

| Option | Reason |
|---|---|
| The existing `dv` script | Right idea and a good source of settings, but it shares the server's home folder and logins with the pods, runs one preview at a time and knows only three projects |
| Docker Compose for each task | Cannot decide shared or new data, sleep, or reuse waiting workspaces |
| Helm or Argo CD for each task | More tools to install, and neither knows about agents, sleep or data |
| Traefik alone | See the proxy point above. The cluster's ingress still stands in front of the runner. |
| Building on sandboxd or Agor | See [spec.md](spec.md#4-what-already-exists) |

## 3. Code layout

```
backend/cmd/shiplog-runner/     start-up and commands
backend/internal/
  tasks/          API side: tasks, templates, settings, events, permissions
  runnerapi/      API side: endpoints the runner calls
  gitprovider/    interface + github/
  preview/
    config/       read and check preview.yml
    plan/         shared-or-new rules; settings merge; no side effects
    runtime/      interface + kubernetes/, later docker/
    data/         interface + postgres/ redis/ minio/
    proxy/        host name → container, sleep, wake
    ledger/       what was created, cleanup
  coding/         interface + claude/ codex/, gateway/ for model keys
frontend/app/(app)/tasks/
```

`plan` is pure: input in, decisions out. That makes the rules cheap to test and lets the "What will be created" screen use the same code as the runner.

Generic parts belong in `kit` by the repo's rule 1. Reuse what is there: `secrets` (encryption), `authtoken` (runner tokens), `storage` (MinIO), `netguard` (address deny list), `pagination`, `httputil`.

## 4. Plug-in points

Each provider is one package plus one registration line. Shapes, not final code:

```go
// coding: one per agent CLI
type Agent interface {
    Name() string
    Check(ctx context.Context, cred Credential) error           // is the login usable?
    Command(t Turn) (Exec, error)                               // what to run for one message
    Parse(line []byte) ([]Event, error)                         // CLI output → common events
}

// data: one per kind of service
type Service interface {
    Kind() string
    Choose(need Need, shared Server) Choice                     // shared or new, with the reason
    Create(ctx context.Context, c Choice, owner Owner) (Values, error)
    Reset(ctx context.Context, owner Owner) error
    Delete(ctx context.Context, owner Owner) error              // safe to repeat
}

// runtime: one per container system
type Runtime interface {
    Create(ctx context.Context, s Spec) (ID, error)
    Start(ctx context.Context, id ID) error
    Stop(ctx context.Context, id ID, grace time.Duration) error
    Exec(ctx context.Context, id ID, e Exec) (Stream, error)
    List(ctx context.Context, labels map[string]string) ([]Container, error)
    Delete(ctx context.Context, id ID) error                    // safe to repeat
}

// gitprovider: one per host
type Provider interface {
    CloneToken(ctx context.Context, repo Repo) (Token, error)   // read-only, one repo
    PushToken(ctx context.Context, repo Repo) (Token, error)    // write, one repo, short-lived
    OpenPR(ctx context.Context, p PRInput) (PR, error)
    UpsertComment(ctx context.Context, pr PR, marker, body string) error
    ListOpenPRs(ctx context.Context, repo Repo, cursor string) ([]PR, string, error)
    ParseWebhook(r *http.Request) (Event, error)
}
```

- LMS already runs Docker and Kubernetes behind one `ContainerRuntime` (`mindforge/backend/internal/labs/runtime.go`). Take its shape and its lessons, not the code.
- Each interface has **one shared contract test** that every provider must pass.
- Do not add a method for a provider that does not exist yet.

## 5. Life of a task

```
queued → preparing → working ⇄ needs_you
                        │  ▲
                        ▼  │ message
                      ready → pr_open → closed
any of these → failed | stopped → (continue) → working
```

The API stores what the user **wants** (`desired`: running, stopped, deleted). The runner reports what **is** (`state`). The runner repeatedly makes the second match the first. A lost message or a restart therefore repairs itself.

| Step | Who | What |
|---|---|---|
| 1 | API | Check permission and limits, merge settings, save task and final settings |
| 2 | Runner | Claim it with a 60-second lease, renewed every 20 seconds |
| 3 | Runner | Take a waiting workspace or make one; fetch the base branch; create the task branch |
| 4a | Runner | Start the agent |
| 4b | Runner | At the same time: create data, start services, open the route |
| 5 | Runner | Stream events and logs to the API |
| 6 | Runner | On finish: run the checks, report changed files, set `ready` |
| 7 | Runner + API | PR: runner pushes, API opens the PR and writes the comment |
| 8 | Runner | On close or delete: clean up, then report `closed` |

**A lost lease** does not start a second copy. A started task belongs to its runner, because its code and data are there. Only that runner can take it back, and it first looks for the containers that already exist. If the machine is gone, the task shows "Runner offline". Moving a task to another machine comes later.

**Agent before data.** The agent can read and edit code at once. Until the database is ready, commands that need it fail, so the first message tells the agent that services are starting and a file `/run/shiplog/status` shows when they are ready.

## 6. Settings and templates

Merge, in `preview/plan`:

```
final = built_in
for layer in [project_default, chosen_template, task_changes]:
    for each field set in layer:
        rules      → append
        env        → merge by name, later wins
        others     → replace
        remember the source of the field
limits = min(limits, instance ceiling)
check: agent connected, model known, branch exists, types defined in the config
```

- Unknown fields are errors.
- The result and the sources are stored on the task (`settings`, `sources`).
- `POST /tasks/resolve` runs the same code without saving, for the preview panel.

What the agent receives, in this order: shiplog's short system note (where services are, how to see logs, do not push), template and task rules, text before the prompt, the prompt, text after it. The repo's own `CLAUDE.md` or `AGENTS.md` is read by the CLI itself.

## 7. Containers

### 7.1 One namespace for each task

- Name: `sl-<instance>-<task>`. Everything of the task is inside, so deleting the namespace deletes all of it.
- Every task can use port 3000, because each service has its own address in its own namespace.
- Services reach each other by name, such as `http://backend:8090`.
- Nothing is opened to the outside except the runner's proxy, through one wildcard ingress.
- Each namespace gets a `ResourceQuota`, a `LimitRange`, the network rules of 7.4 and the `restricted` Pod Security level **before** any pod starts.
- Waiting workspaces are namespaces too. A namespace cannot be renamed, so its name is a random id and the task is a label on it.

On Docker the same idea is one network for each task, with the runner joined to it.

### 7.2 Containers of a full-stack task

| Container (its own pod) | Image | Gets |
|---|---|---|
| `agent` | project image + agent CLI | code volume, the task's data values, gateway address |
| `frontend`, `backend` | project image | code volume, own environment values |
| `redis` | `redis:7-alpine` | nothing else |

The agent can run tests because it has the project's tools and the task's own database. The services never see a model credential.

All pods of a task share one code volume. The usual k3s volume type can be used from one node only, so a task's pods are kept on the same node.

### 7.3 Hardening

Non-root user, all capabilities dropped, no privilege escalation, default seccomp, limits on memory, CPU and processes, no host folders, no host network, and **no Kubernetes token in the pod**. Pod Security `restricted` refuses a pod that breaks most of these, even if the runner has a bug. The LMS lab pods already run in a similar way.

**The runner's own rights.** It must create and delete namespaces, which is a strong right: on its own it could also delete unrelated ones. So:

- Its role lists only the kinds it needs and leaves out cluster settings, nodes and other roles.
- An admission policy in the cluster refuses any change by the runner outside namespaces that start with `sl-<instance>-`. This is checked by Kubernetes, not by our code (**check**, milestone 1).
- The test k3s machine also runs real apps, so this must work before the runner is installed there for good.

The k3s default volume type does not enforce a size. The runner checks volume sizes and stops a task that passes its limit (**check**, milestone 3).

### 7.4 Outgoing traffic

Public internet is allowed, since installs and docs need it. Blocked: private ranges, the server itself, the cloud metadata address, the Kubernetes API, shiplog's API and database, other tasks, every other app in the cluster. Allowed exceptions: cluster DNS, the shared data servers and the model gateway, on their ports only.

This is a `NetworkPolicy` in each namespace. Things to prove (**check**, milestone 1):

| Risk | Answer |
|---|---|
| The cluster ignores network policies (some do) | The runner tests it at start and refuses to run tasks if blocking does not work |
| Rules start a moment after the pod | A first step in each pod waits until a blocked address really is blocked |
| The server's own address may be treated differently | Tested by itself; if open, a firewall rule on the server closes it |
| Private addresses outside the usual ranges, such as Tailscale's `100.64.0.0/10` | Listed explicitly |

An admin can turn the protection off for a machine. The screen then shows it.

### 7.5 Fast start

Slow parts and the answer to each:

| Slow part | Answer |
|---|---|
| Building the toolchain | The default image has Go, Node, Bun and Python. A project may name its own image. |
| Installing packages | Done once in `prepare`; the result is kept for each project and copied into new tasks |
| Cloning | A bare copy of the repo for each project on the runner; a task only fetches what is new |
| Creating the workspace | A few waiting workspaces: pods started, code at a recent base commit |
| Migrating and seeding | Copy a ready template database |
| Building after each edit | Dev servers with live reload; no image build |

- "Project image" means the toolchain image (or the project's `image:`) plus the kept result of `prepare`, keyed by `prepare.watch` (or, without `watch`, the commit). Only base-branch tasks share one. Building a project's own Dockerfile inside the cluster needs a separate build tool (BuildKit) and is **not** in milestone 6; a project that needs other tools names its `image:`.
- The project image is rebuilt when a file in `prepare.watch` changes on the base branch, or when it is older than `SHIPLOG_IMAGE_MAX_AGE` (default 7 days). An old one is still given to the task that needs it at once, and a refresh Job builds the new one beside it. The new one replaces it only when its upload check passes; on failure the old one stays and is tried again after an hour. One refresh per project image at a time.
- **Cloning:** one bare repo for each project and repo on the runner (`SHIPLOG_REPO_CACHE_MIB`, least recently used removed). A task fetches only its commit with a clone token that lives in memory for that fetch and reaches git only through its environment, then `git archive` gives the same code archive as before. Without the GitHub App, on a fetch failure and for fork PRs, the code comes from GitHub's archive as before.
- **Waiting workspaces:** `SHIPLOG_POOL_SIZE` (default 1) for each project of which this runner ran a task in the last day, at most `SHIPLOG_POOL_MAX` in all. Made only when the repo cache works, the config at the base head is approved and the project image exists. A waiting workspace is a namespace with the agent pod and the code at the base head; it is taken by a new task of that project on the base branch with the same disk size (never a fork PR), which then adds its data, secrets and services and refills the code at its own commit. They count toward memory limits and are the first thing removed when memory is short. One that falls behind the base head, or whose project is no longer used, is deleted and made again.
- A waiting workspace holds **no** secrets, credentials, passes or task data, and its agent pod runs `sleep infinity` with only the gateway addresses. Those are added when it is assigned.
- **Migrating and seeding:** the task's database is a copy of a template database, keyed by the hash of the migration and seed files (milestones 1b and 3). A waiting workspace makes no database; the copy is made when a task takes it, while the agent starts.
- The ready event names the path ("waiting workspace" or "new workspace"; "project image reused" or "built"), so the start times of spec §15 can be measured from the timeline.
- Caches are never shared between projects, or with fork PRs.

### 7.6 Sleep and wake

- A `ready` task with no visit for its idle time (setting `idle_minutes`, 5 to 1440, default `SHIPLOG_TASK_IDLE_MINUTES` = 30), no queued or running message, no push and no running Job goes to sleep: the pods of code services scale to zero. Volume, routes and data containers (the task's own Postgres, Redis and MinIO keep running, as their data lives in the pod) stay. The task's state is `asleep`. Waiting workspaces never sleep.
- Every proxied request counts as a visit when it starts, except WebSocket upgrades and live-reload streams (`Accept: text/event-stream`, `text/x-vite-ping`), or a forgotten tab would keep a preview awake. Requests to a shared backend through the backend proxy count for that backend.
- While asleep the proxy forwards nothing. A page load (a `GET`/`HEAD` navigation, not a WebSocket) gets a "Waking up" page that reloads itself every 3 seconds, without script, and starts the pods. Other requests get "This preview is asleep" and do not wake it, so a background tab's reconnect loop cannot keep it up. A queued message or a push also wakes the task.
- A runner restart keeps an asleep task asleep until a wake.
- Asleep tasks still count toward memory limits; a wake never waits for room.
- After 14 days asleep, the task's owner is asked whether to delete it or keep it (**Keep** restarts the 14 days). Nothing is deleted automatically except when a PR closes or a user deletes the task.

### 7.7 The shared backend

- One for each project, from the base branch, with its own data. Started by the first UI-only task, sleeping like any preview.
- Updated when the base branch changes and no UI-only task is working.
- UI-only tasks reach it through the runner's proxy, never by joining its network.

**When a UI-only task leaves its folders:** the runner watches the changed files. Any change outside `types.ui` pauses backend routing, creates the task's data, starts its own backend and then points the frontend at it. The shared backend never runs a task's code.

## 8. Proxy and links

- On a server or cluster: `https://<name>.<your preview domain>`, with a wildcard DNS record and certificate, and a sign-in in front. One wildcard ingress sends all of them to the runner.
- On a private network without a domain, a name service such as `nip.io` works, as `dv` does today with the server's Tailscale address. That service then sees the names people look up.
- On one computer with Docker: `http://<name>.preview.localhost:<port>`.
- Names are `<task number>-<project>`, plus random letters on public servers so they cannot be guessed.
- WebSockets pass through, which live reload needs.
- **Showing it inside the dashboard.** Many apps forbid being framed. For previews only, the proxy replaces `X-Frame-Options` and `frame-ancestors` with the dashboard's address. If an app still refuses, "open in new tab" works.
- **Cookies.** Previews use another host name than the dashboard. The proxy also removes shiplog's own cookies from forwarded requests, and drops any `Set-Cookie` whose domain is wider than the preview's host.
- Apps that check the host or origin need the preview address. For MindForge: `NEXT_ALLOWED_DEV_ORIGINS`, `FRONTEND_URL`, `CORS_EXTRA_ORIGINS`.

## 9. Data

### 9.1 Postgres

Names: database and login are both `sl_<instance>_<task>`.

Prepare a template once for each project and set of migrations:

1. Create the database as administrator, and the extensions the config names. `pg_stat_statements`, which MindForge uses, needs an administrator; task logins must not be one.
2. Run migrations and seed as a temporary login, `sl_<instance>_<project>_tpl`.
3. Close it to connections. Postgres refuses to copy a database that is in use.

For a task:

```sql
CREATE ROLE sl_x_12 LOGIN PASSWORD '…' CONNECTION LIMIT 40;
CREATE DATABASE sl_x_12 TEMPLATE sl_x_mindforge_tpl;       -- owned by the administrator for now
REVOKE CONNECT ON DATABASE sl_x_12 FROM PUBLIC;
-- connected to sl_x_12:
REASSIGN OWNED BY sl_x_mindforge_tpl TO sl_x_12;           -- copied tables keep their old owner
-- then:
ALTER DATABASE sl_x_12 OWNER TO sl_x_12;
```

- `REASSIGN OWNED` also moves databases owned by the old login. The template database must therefore belong to the administrator, never to the template login. This gets its own test.
- Postgres lets every login connect to new databases by default, so the `REVOKE` is required on the template and on each copy.
- Postgres 18 can clone files for near-instant copies on some disks. Use it when available; do not depend on it.
- The template is keyed by a hash of the migration and seed files, so a change on the base branch makes a new one.
- The task's own migrations run when its backend starts, on its own copy.
- Delete: end connections, `DROP DATABASE … WITH (FORCE)`, `DROP ROLE`.

### 9.2 Redis

Its own container by default, 64 MB, no saving to disk. A shared Redis is safe only if the app puts a prefix on every key **and** channel. MindForge uses fixed names for keys and for its invalidation channel, and no prefix setting was found, so it gets its own.

If the config sets `prefix_env`, the shared server is used with a login limited to that prefix (`~prefix:* &prefix:*`), so a missed prefix fails loudly instead of leaking.

### 9.3 MinIO

One bucket and one login for each task, with a policy for that bucket only. Seed files are copied in from a folder in the repo. Delete empties the bucket, then removes it and the login.

### 9.4 Seeds

Seeds must be made-up data. Copying production data is not supported.

## 10. Coding agents

### 10.1 How they run

One process for each message, inside the `agent` container, printing one JSON event per line:

| | Claude Code (2.1.353 checked) | Codex (0.147.0 checked) |
|---|---|---|
| Run | `claude -p --output-format stream-json --verbose` | `codex exec --json --skip-git-repo-check`, prompt on stdin (`-`) |
| Continue | `--resume <session>` | `codex exec resume <session>` |
| Model | `--model`, `--effort` | `-m`, `-c` |
| Extra rules | `--append-system-prompt` | written into the first message, inside `<shiplog-instructions>` |
| Permissions | `--permission-mode bypassPermissions` | `--dangerously-bypass-approvals-and-sandbox` |
| Gateway address, pass | `ANTHROPIC_BASE_URL`, `ANTHROPIC_API_KEY` (`x-api-key`) | `OPENAI_BASE_URL` (gateway + `/v1`), `CODEX_API_KEY` (`Authorization: Bearer`) |
| Sessions | `$HOME/.claude` | `$HOME/.codex` |

- Both CLIs are in one agent image, and the agent pod's environment holds every agent's gateway address, so switching agent never restarts the pod. Each adapter (`internal/coding/claude`, `internal/coding/codex`) passes the same contract test (`codingtest`); `coding/agents` lists them.

- The flags were read from each tool's help text. The runs themselves are a **check** for milestones 2 and 6.
- Turning off the CLI's own prompts is acceptable only because the container is the boundary. It must never be done on the host.
- One process for each message means a crash loses at most one turn, and switching agents is simple.
- CLI versions are pinned in the agent image and updated by a normal PR with recorded output as test data.

### 10.2 Common events

`message`, `thinking` (only if the CLI gives it), `tool_started`, `tool_finished`, `file_changed`, `question`, `usage`, `turn_finished`, `error`. An unknown line is stored as `raw` and shown folded, never dropped and never fatal.

Large tool output is cut to 16 KB for each event; the full text stays on the runner until the task is deleted.

### 10.3 Switching agent

Sessions cannot move between CLIs. The new agent gets the code as it is, plus a handover (at most 8 KiB) appended to its first turn's rules: the original prompt, the 10 latest later messages, the previous agent's last reply and the list of changed files. Switching is refused while a message is queued or running, and needs a key for the new provider. The chat shows where the switch happened ("Switched to Codex").

### 10.4 Messages while it works

They are queued and sent as the next turn. **Stop** ends the process, keeps the files and session, and the next message continues.

## 11. Git

As built in milestone 5 ([contract §3](../../openspec/changes/m5/contracts.md#3-flows)).

- **A synthetic base commit.** The code arrives as GitHub's tar archive, without history. Before the agent's first turn the runner runs, in the agent container and with no token: `git init -b shiplog`, `git add -A` (the repo's own `.gitignore` applies), one commit `shiplog base <commit>`, tag `shiplog-base`. It does this only when `/code/.git` does not exist yet.
- The agent may commit on that branch; it must not push, move `shiplog-base` or add remotes. Its system note says so.
- **After every turn** (done, failed or stopped) and before a push, the runner commits what is left, so no work is lost, and reports the work: `HEAD` and `git diff --numstat shiplog-base HEAD` (path, lines added and removed, binary). The API stores only these numbers in `tasks.changes`, at most 256 KiB, never file content. The Changes tab and Compare read them.
- **Getting work out safely.** The agent controls the workspace's `.git` folder, and git runs programs named in its config and hooks. So a token must never be used there:
  1. In the agent container, with no token: `git bundle create - HEAD refs/tags/shiplog-base`, streamed into the runner's cache.
  2. The API mints a push token: this repo only, Contents write, at most one hour.
  3. A clean throwaway Job (the toolchain image, no code, no code volume, the token only in its Secret, 256 MiB, 10 minutes) fetches the bundle into a fresh repo with no hooks, and the base commit from GitHub.
  4. It checks that `shiplog-base` is the root of the bundle's history, then **replays** each first-parent commit after it onto the real base commit, as a diff, keeping author, dates and message. Files left out of the archive by `export-ignore` are therefore never pushed as deletions. The replay is deterministic, so a second push makes the same commits and is a fast-forward.
  5. Push to `refs/heads/<branch>`. Never forced: a branch that moved on GitHub is rejected. Then revoke the token.
- Reasons a push fails, shown with a sentence: `rejected` (the branch moved), `permission` (the App lacks write access), `workflow` (GitHub refuses changes to workflow files from Apps), `empty` (nothing to push), `error`, and `pr` (pushed, but opening the PR failed; asking again opens it).
- **The API** opens the PR and writes the comment, so the runner never holds a token that can do that.
- The PR title and body are prefilled (the task's title, the agent's last reply and a link to the task) and shown for editing first. ponytail: the agent's last reply stands in for a drafted description; ask the agent in a dedicated turn if replies prove a poor fit.
- Default branch: `task/<number>-<slug of the title>`, editable until the first successful push.
- Deleting a task with unpushed work asks first.
- Shiplog never merges, approves or closes a PR.

## 12. PR previews

When a project turns on **PR previews**, each PR on its repos gets its own preview task (kind `pr`): no agent, full stack, `ref` `pull/<number>`.

| Event | Result |
|---|---|
| Opened, reopened | Create preview; comment with the link |
| New push | Update code in the same preview; same link, same data |
| Closed, merged | Remove everything |
| Marked with a "no preview" label | Remove, do not recreate |

- A PR that shiplog opened for a task is not previewed twice: the task itself follows it, and closing or merging the PR deletes the task (its record, chat and PR link stay).
- Webhooks queue a sync job for the PR, in the transaction that records the delivery (verified, stored once by delivery id, as today). The job reads the PR from GitHub, so the order of events does not matter.
- **One-minute check.** Installs without a public address receive no webhooks, so the API itself lists open PRs every `SHIPLOG_PR_CHECK_INTERVAL` (default one minute) with a conditional request, and queues the sync job for each PR that changed. The runner is not involved.
- One comment for each PR, found by a hidden marker and edited in place, with the link and the preview's state. ponytail: no GitHub deployment status yet; the comment carries the link. Add it with the Deployments permission when the PR page should show an environment.
- **Fork PRs** wait for an owner's or admin's approval of **each new commit** and get no secrets.
- A PR that changes `.shiplog/` keeps today's approval of each config hash. "The base branch's version until an admin approves the new one" is not built.
- A `localhost` link works only on that machine, and the comment says so.

## 13. Cleanup

Leftovers are the most likely bug, so this is designed first.

1. **Record before create.** `creating` is written, then the thing is made, then `created`.
2. **Marks.** Namespaces, and Docker objects later, carry the labels `shiplog.instance` and `shiplog.task`. Databases, logins and buckets use the `sl_<instance>_<task>` name.
3. **Fixed order**: close route → stop all pods → drop database, bucket and logins → delete the namespace and wait until it is gone → close record. The record comes last because a namespace can get stuck while deleting; the dashboard then says what holds it.
4. **Every step can be repeated.** "Already gone" is success.
5. **Repair loop** on start and every 5 minutes:

| Record | Real thing | Action |
|---|---|---|
| yes, wanted | exists | nothing |
| yes, wanted | missing | recreate, or mark the preview broken |
| yes, being deleted | exists | continue deleting |
| yes, being deleted | missing | close the record |
| **no** | exists with our mark | **show to the user; do not delete** |

6. It deletes only what has **both** a record and a matching mark. **One exception:** a waiting workspace's namespace (label `shiplog.pool` and this instance's labels) that the runner does not hold in memory, after a restart, is deleted at once without a record. It holds no data, secret or work, and a task records it (`created`) before it touches it.
7. A step that fails 5 times is shown in the dashboard with the exact name of what is left.

The runner keeps its records in a local file until it can report to the API, so cleanup works while the API is down.

## 14. Tables

Migration `008_tasks.sql`, extended by later milestones (milestone 5 below). All queries go through the project's workspace and the existing visibility check. Sketch:

```sql
CREATE TABLE runners (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID REFERENCES workspaces(id) ON DELETE CASCADE,   -- NULL: shared by the install
    name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    labels       TEXT[] NOT NULL DEFAULT '{}',         -- a project can ask for a label
    token_hash   TEXT NOT NULL UNIQUE,
    version      TEXT NOT NULL DEFAULT '',
    capacity     JSONB NOT NULL DEFAULT '{}',        -- memory, cpu, limits, in use
    last_seen_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE preview_configs (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    repo_id     UUID NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    sha256      TEXT NOT NULL,                       -- file plus the image or Dockerfile it names
    parsed      JSONB NOT NULL,
    approved_by UUID REFERENCES users(id) ON DELETE SET NULL,
    approved_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (repo_id, sha256)
);

CREATE TABLE project_secrets (
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name       TEXT NOT NULL CHECK (name ~ '^[A-Z][A-Z0-9_]{0,99}$'),
    value_enc  TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, name)
);

CREATE TABLE task_templates (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id   UUID REFERENCES projects(id) ON DELETE CASCADE,   -- NULL: whole workspace
    name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    settings     JSONB NOT NULL DEFAULT '{}',
    is_default   BOOLEAN NOT NULL DEFAULT false,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (NOT is_default OR project_id IS NOT NULL)
);
CREATE UNIQUE INDEX task_templates_default_idx ON task_templates (project_id) WHERE is_default;

CREATE TABLE tasks (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    repo_id      UUID NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
    number       INT  NOT NULL,                      -- 1, 2, 3 within the project
    kind         TEXT NOT NULL CHECK (kind IN ('task', 'backend', 'pr')),
    title        TEXT NOT NULL,
    prompt       TEXT NOT NULL DEFAULT '',
    settings     JSONB NOT NULL,                     -- final, never changed by a template edit
    sources      JSONB NOT NULL,
    base_sha     TEXT NOT NULL DEFAULT '',
    desired      TEXT NOT NULL DEFAULT 'running' CHECK (desired IN ('running', 'stopped', 'deleted')),
    state        TEXT NOT NULL DEFAULT 'queued',
    state_reason TEXT NOT NULL DEFAULT '',
    preview      TEXT NOT NULL DEFAULT 'none',
    preview_url  TEXT NOT NULL DEFAULT '',
    runner_id    UUID REFERENCES runners(id) ON DELETE SET NULL,
    lease_until  TIMESTAMPTZ,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (project_id, number)
);
CREATE INDEX tasks_due_idx ON tasks (created_at) WHERE state = 'queued';

CREATE TABLE task_messages (
    id         BIGSERIAL PRIMARY KEY,
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    user_id    UUID REFERENCES users(id) ON DELETE SET NULL,
    body       TEXT NOT NULL,
    settings   JSONB NOT NULL DEFAULT '{}',          -- agent, model or rules from here on
    status     TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'sent', 'done', 'failed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE task_events (
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    seq        BIGINT NOT NULL,                      -- given by the runner; repeats are ignored
    kind       TEXT NOT NULL,
    body       JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, seq)
);

CREATE TABLE task_resources (
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL,                        -- container, network, volume, database, …
    name       TEXT NOT NULL,
    shared     BOOLEAN NOT NULL DEFAULT false,
    reason     TEXT NOT NULL DEFAULT '',
    state      TEXT NOT NULL CHECK (state IN ('creating', 'created', 'deleting', 'deleted')),
    last_error TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, kind, name)
);

CREATE TABLE task_limits (                           -- no row: the install's defaults
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id      UUID REFERENCES users(id) ON DELETE CASCADE,        -- NULL: whole workspace
    max_awake    INT CHECK (max_awake > 0),
    max_memory   BIGINT CHECK (max_memory > 0),
    UNIQUE NULLS NOT DISTINCT (workspace_id, user_id)
);

CREATE TABLE workspace_agent_keys (                  -- API keys only, never CLI logins
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    provider     TEXT NOT NULL,
    name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    value_enc    TEXT NOT NULL,
    last4        TEXT NOT NULL,
    paused_at    TIMESTAMPTZ,
    limits       JSONB NOT NULL DEFAULT '{}',        -- tokens per task and day, models, requests a minute
    project_ids  UUID[],                             -- NULL: every project
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE agent_usage (                           -- written by the gateway, read for Usage and limits
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    key_ref    TEXT NOT NULL,                        -- which key, never its value
    model      TEXT NOT NULL,
    day        DATE NOT NULL,
    requests   INT NOT NULL DEFAULT 0,
    tokens_in  BIGINT NOT NULL DEFAULT 0,
    tokens_out BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (task_id, key_ref, model, day)
);

CREATE TABLE agent_credentials (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider   TEXT NOT NULL,                        -- claude, codex
    kind       TEXT NOT NULL CHECK (kind IN ('api_key', 'cli_login')),
    value_enc  TEXT NOT NULL DEFAULT '',             -- empty for cli_login: it stays on the runner
    last4      TEXT NOT NULL DEFAULT '',
    paused_at  TIMESTAMPTZ,
    limits     JSONB NOT NULL DEFAULT '{}',
    checked_at TIMESTAMPTZ,
    PRIMARY KEY (user_id, provider)
);
```

**A trap to solve in the migration:** deleting a project or workspace cascades to its tasks, and the record of what to clean up would vanish with them. So deleting a project with live tasks is refused until those tasks are closed, and the runner's local record is a second line of defence.

**Milestone 5** (`015_tasks_m5.sql`, [contract §2](../../openspec/changes/m5/contracts.md#2-schema-015_tasks_m5sql-the-only-migration)):

```sql
ALTER TABLE tasks
    ADD COLUMN branch            TEXT NOT NULL DEFAULT '',   -- fixed once a push succeeded
    ADD COLUMN pr_number         INT,                        -- PR opened for the task, or the PR a kind 'pr' task shows
    ADD COLUMN pr_url            TEXT NOT NULL DEFAULT '',
    ADD COLUMN pr_state          TEXT NOT NULL DEFAULT '',   -- '', open, closed, merged
    ADD COLUMN pr_head_sha       TEXT NOT NULL DEFAULT '',
    ADD COLUMN pr_fork           BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN pr_approved_sha   TEXT NOT NULL DEFAULT '',   -- fork PRs: the last head an admin approved
    ADD COLUMN pr_approved_by    UUID,
    ADD COLUMN pr_comment_id     BIGINT,                     -- the one preview comment
    ADD COLUMN work_head         TEXT NOT NULL DEFAULT '',   -- the workspace's HEAD after the last turn
    ADD COLUMN changes           JSONB NOT NULL DEFAULT '[]',-- numstat only: path, added, removed, binary; at most 256 KiB
    ADD COLUMN changes_truncated BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN pushed_work_head  TEXT NOT NULL DEFAULT '',
    ADD COLUMN pushed_sha        TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN pr_previews BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE task_pushes (                           -- one row per push request
    id         BIGSERIAL PRIMARY KEY,
    task_id    UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    status     TEXT NOT NULL,                        -- queued, running, done, failed
    branch     TEXT NOT NULL,
    open_pr    BOOLEAN NOT NULL,                     -- with pr_title, pr_body, pr_draft
    reason     TEXT NOT NULL,                        -- rejected, permission, workflow, empty, error, pr
    detail     TEXT NOT NULL,
    head_sha   TEXT NOT NULL
);                                                   -- at most one queued or running per task
```

A task has **unpushed** work when it has an agent, `changes` is not empty and `work_head <> pushed_work_head`. A PR preview runs one task per open PR of a project repo, and a PR belongs to at most one task of a workspace for ever.

`users.anthropic_key_enc` already exists for the browser agent. Reuse it as the Claude API key instead of asking twice.

## 15. API

Same rules as today: session or MCP token, CSRF for browsers, keyset pages, `[]` not `null`.

| Method and path | Purpose |
|---|---|
| `GET /api/tasks?project=&state=&agent=&cursor=` | list |
| `POST /api/projects/{id}/tasks` | create; `Idempotency-Key` stops double clicks |
| `POST /api/projects/{id}/tasks/resolve` | final settings, sources and data choices, without starting |
| `GET /api/tasks/{id}` | detail with resources |
| `POST /api/tasks/{id}/messages` | send a message; may change agent, model or rules |
| `POST /api/tasks/{id}/stop`, `/continue`, `/restart`, `/reset-data` | actions |
| `GET /api/tasks/{id}/pull-request/draft` | prefilled branch, base, title and body |
| `POST /api/tasks/{id}/pull-request` | branch, title, body, draft: push, then open the PR (`202` with the push) |
| `POST /api/tasks/{id}/push` | push new work to the task's branch (`202`) |
| `POST /api/tasks/{id}/approve-commit` | owners and admins: run a fork PR's new commit |
| `GET/PUT /api/projects/{slug}/pr-previews` | PR previews on or off (owners and admins change it) |
| `DELETE /api/tasks/{id}?discard=true` | delete; without `discard`, unpushed work gives `409` |
| `GET /api/tasks/{id}/events` | live stream, continues from `Last-Event-ID` |
| `GET /api/tasks/{id}/changes` | changed files with line counts, as the runner reported them after the last turn (stored, no content) |
| `GET /api/tasks/{id}/logs?service=` | logs; asked from the runner and not stored |
| `GET/POST/PATCH/DELETE /api/task-templates` | templates |
| `GET/PUT /api/projects/{id}/preview-config`, `POST …/approve` | config |
| `PUT/DELETE /api/projects/{id}/secrets/{name}` | write-only secrets |

The live stream follows the browser agent, which already uses server-sent events (`internal/agent/http.go`).

**Runner endpoints**, with a runner token:

| Path | Purpose |
|---|---|
| `POST /api/runner/hello` | version, capacity; gets limits |
| `POST /api/runner/poll` | waits up to 25 seconds for work: tasks to match, messages, push requests |
| `POST /api/runner/tasks/{id}/events` | batches of events and state, with sequence numbers |
| `POST /api/runner/tasks/{id}/answers/{request}` | logs that were asked for |
| `POST /api/runner/tasks/{id}/work` | the workspace's HEAD and changed files after a turn |
| `POST /api/runner/tasks/{id}/pushes/{push}` | push state: running, done or failed with a reason |
| `POST /api/runner/tasks/{id}/pushes/{push}/token` | push token for that task's repo only, while that push runs |
| `POST /api/runner/tasks/{id}/secrets` | values that task's config names |

A runner can ask only about tasks assigned to it. API and runner refuse to work together if their major versions differ, and say which one to update.

MCP gets `create_task`, `task_status` and `send_task_message` once the screens work.

## 16. Limits

Starting values, corrected after milestone 1:

| Limit | Default |
|---|---|
| Memory for a task | 4 GB |
| Memory for all tasks | set by the admin; suggested: 60% of what is free when the runner is installed, so other apps keep their share |
| Running previews | what fits in that memory, at most 5 |
| Agent run time for a message | 60 minutes |
| Idle before sleep | 30 minutes |
| Processes in a container | 512 |
| Volume for a task | 10 GB |
| Waiting workspaces | 1 for each recently used project |
| Tasks waiting for each user | 20 |

A MindForge preview is allowed up to 4 GB today (2 GB for each of two services), and its build tools can use that. The test k3s machine had about 5.7 GB free of 11.7 GB on 2026-12-21. That is room for about one full-stack MindForge task plus one or two UI-only tasks awake, a guess until milestone 1 measures it. UI-only tasks and sleep therefore matter.

### 16.1 Many users: who goes next

Limits apply at four levels, and all must have room: machine, workspace, person, task.

When there is room, the next task is chosen like this:

1. Leave out tasks whose workspace or person is at a limit.
2. Take the workspace with the least memory in use, then the person in it with the least.
3. Take that person's oldest task.
4. Put it on a machine the project may use, with enough free memory. Prefer one that already has the project's image.

So a person with 20 waiting tasks does not block someone with one. The choice is made in one database transaction, so two machines cannot take the same task or pass a limit together.

### 16.2 Many machines

- **Kubernetes:** one runner for each cluster. Adding a server to the cluster is enough; Kubernetes places the pods. Runners in other clusters can be added too.
- **Docker:** one runner for each machine (not built yet).
- "Machine" below means whatever one runner controls. Each has its own token, its own shared Postgres and MinIO, and its own template databases and images.
- Preview links must reach the right machine. Each runner has its own preview domain, such as `*.m2.preview.example.com`, so no central router is needed.
- Adding a machine: create a runner in Settings → Runners, start it with its token. Removing one: "Stop new tasks", wait for or delete its tasks, then delete the runner. [deploy/runner/README.md](../../deploy/runner/README.md) "Many machines" has the steps.

Built in milestone 4:

- **Labels.** Each runner has labels, set in Settings → Runners. A task's `settings.labels` pick runners: a runner claims a task only when it has all of them.
- **Draining.** "Stop new tasks" (`accepting` false) makes a runner claim nothing new; it keeps the tasks it has.
- **Install runners.** A runner with no workspace, made by an install admin (`SHIPLOG_INSTALL_ADMINS`), takes tasks of every workspace that allows install runners (on by default, a switch in Settings → Task limits). Every runner route checks that the task is assigned to the calling runner and uses the task's own workspace.
- **One claim lock.** All claims of the install take one database lock, so a workspace runner and an install runner cannot pass a limit together. Its ceiling is claim throughput across workspaces; per-workspace locks taken in id order would lift it.

Not built:

- Preferring a runner that already has the project's image (step 4 of 16.1 takes any runner that fits).
- Moving a task between runners. A task stays on the runner that claimed it until it closes.

### 16.3 Between workspaces

- Images, caches and template databases belong to a project and are never shared with another.
- Shared Postgres and MinIO use a login for each task. A workspace can choose its own servers instead.
- Every event, log, file and token request is checked against the task's workspace, on the API side.
- `runtime_class` on a runner selects stronger isolation, such as gVisor or Kata. A public service must also give each workspace its own data servers. Sign-up by strangers stays off until both exist and are tested.

## 17. Seeing what happens

- Runner logs are structured and carry the task number. Secrets are replaced before writing.
- Each preparation step records its time, shown in Details and used for the speed goals.
- `shiplog-runner doctor` checks the cluster or Docker, rights, memory, disk, network rules, API connection and leftovers.
- No telemetry is sent anywhere.

## 18. Tests

| Level | Covers |
|---|---|
| Unit | config errors, settings merge, shared-or-new rules, who goes next, event parsing from recorded CLI output |
| Contract | every provider of each interface |
| Real cluster (a small k3s in CI), later real Docker too | start, isolation, kill at each step of create and delete, sleep and wake |
| Real Postgres / MinIO / Redis | one task cannot open another's data; `REASSIGN OWNED` case |
| Two workspaces | every endpoint refuses the other workspace; limits hold when two runners ask at once |
| Fake agent | a small program that prints recorded events, so CI needs no model key |
| Browser | create, message, preview, delete; 375px; light and dark |
| By hand before release | real Claude and Codex, real GitHub PR and fork |

## 19. Main risks

| Risk | Answer |
|---|---|
| Memory | UI-only tasks, sleep, limits; measured in milestone 1 |
| Runner could harm other apps in the cluster | Admission policy and quota, proved in milestone 1 before a lasting install |
| Network rules not enforced | First thing to prove in milestone 1; the runner refuses to work without them |
| Two runtimes to maintain | One interface, one contract test; Docker starts only when Kubernetes works end to end |
| Projects that cannot run from one file | Try MindForge, shiplog and FMS before release |
| Containers are not a full wall | Said plainly in [security.md](security.md); trusted teams only until stronger isolation exists |
| Agent CLIs change their output | Pinned versions, unknown lines tolerated, recorded tests |
| Provider login rules change | API keys always work; terms checked again before release |
| Scope: shiplog is already large | Tasks stay hidden until a runner is connected; milestones can stop at any point |
