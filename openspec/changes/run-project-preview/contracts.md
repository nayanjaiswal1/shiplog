# Contracts for the first working version (milestone 1a)

Every piece of milestone 1a is built against this file. Code that disagrees with it is wrong; change this file first, in the same PR.

Already written and fixed (read them, do not change their meaning):

- `backend/internal/store/migrations/008_tasks.sql`: tables `runners`, `preview_configs`, `tasks`, `task_events`
- `009_task_idempotency.sql` (`tasks.idempotency_key`) and `010_task_generation_seq.sql` (`task_generation_seq`) extend it
- `backend/internal/runnerapi/`: wire types between API and runner, ticket and cookie signing, `Derive`
- `backend/internal/preview/runtime/runtime.go`: the `Runtime` interface, labels, `Namespace()`

## What 1a does

A workspace owner or admin registers a runner, which shows a one-time token. They install the runner in a cluster with that token. A member presses **Start preview** on a project, picks a repo of that project and a branch. The runner:

1. claims the task,
2. downloads the code at the exact commit from the API,
3. reads `.shiplog/preview.yml`,
4. stops with "needs approval" until an owner or admin approves that exact file in the dashboard,
5. creates the namespace, its limits and network rules, then the services,
6. reports `ready`.

The member opens the link and sees the app. **Delete** removes the namespace and closes the task.

Not in 1a: coding agents, data services (Postgres, Redis, MinIO), `prepare`, a default image, sleep, PR previews, shared runners. The config reader refuses those keys with "not supported yet". It does not ignore them.

## Tables

See `008_tasks.sql`. Rules:

- Every user-facing query is scoped to the caller's active workspace (`workspaces.FromContext`). A member sees tasks of projects they can see (`projects.Store.Get` or `List` visibility).
- `tasks.number` is per workspace: `SELECT COALESCE(max(number),0)+1 ... FOR UPDATE` on the workspace row, inside the insert's transaction.
- `preview_host` = `<number>-<project slug, cut to 30>-<10 random base32 lower-case letters>`. It must not be guessable.
- `preview_key_enc` = 32 random bytes, base64, encrypted with the app's `secrets.Vault`.
- Every change to `desired`, or a new approval for the project, does `generation = nextval('task_generation_seq'), updated_at = now()`. One sequence for all tasks, so a change to a task whose generation is below the runner's `since` still wakes its poll.
- A task whose project was deleted (`project_id` NULL) is visible to its creator and to owners and admins, so it can still be deleted.
- Multi-table writes run in one transaction.

## User API (session cookie + CSRF, under `workspaces.Middleware`)

JSON field names are fixed. Lists return `{"items": [...], "next_cursor": ""}` with keyset cursors (kit `pagination`), at most 50 per page, and `[]`, never `null`.

| Method, path | Who | Body / answer |
|---|---|---|
| `GET /api/tasks?cursor=` | member | `items`: `TaskSummary` |
| `POST /api/tasks` | member | `{"project":"<slug>","repo":"owner/name","ref":"main","title":"..."}` → `201 TaskDetail`. `ref` is resolved to a commit with the workspace's GitHub client. `repo` must belong to the project. `title` defaults to `ref`. Header `Idempotency-Key` (≤100 chars): the same key from the same user in the same workspace within 24 h returns the first task. 409 if the workspace has no runner. |
| `GET /api/tasks/{id}` | member | `TaskDetail` |
| `DELETE /api/tasks/{id}` | creator, or owner/admin | `204`. Sets `desired='deleted'`. If no runner ever claimed it (`runner_id IS NULL`), closes it at once. |
| `POST /api/tasks/{id}/open` | member who can see it | `{"url":"<preview url>/__shiplog/open?t=<ticket>"}`. Only when `state='ready'`, else 409. |
| `POST /api/projects/{slug}/preview-config/{sha256}/approve` | owner/admin | `204`. Approves that body for the project and bumps `generation` of the project's tasks that are not closed. 404 if no runner reported that hash for the project; approving an approved hash is a 204 with no bump. |
| `GET /api/runners` | member | `items`: `Runner` |
| `POST /api/runners` | owner/admin | `{"name":"..."}` → `201 {"runner": Runner, "token": "slr_..."}`. The token is shown once and stored only as `authtoken.Hash`. `instance` is 8 random `[a-z0-9]`. |
| `DELETE /api/runners/{id}` | owner/admin | `204`. 409 while it has tasks that are not closed. |

```ts
type TaskSummary = {
  id: string; number: number; title: string;
  project: { slug: string; name: string } | null;
  repo: string; ref: string; commit: string;
  desired: "running" | "deleted";
  state: "queued"|"preparing"|"needs_approval"|"starting"|"ready"|"failed"|"deleting"|"closed";
  detail: string; created_by: { login: string } | null;
  created_at: string; updated_at: string;
};
type TaskDetail = TaskSummary & {
  runner: { id: string; name: string; online: boolean } | null;  // online: last_seen_at within 60 s
  preview_url: string;              // "" until ready
  config: { sha256: string; body: string; approved: boolean } | null;
  events: { id: number; at: string; level: "info"|"warn"|"error"; message: string }[]; // last 200, oldest first
  can_delete: boolean; can_approve: boolean;
};
type Runner = { id: string; name: string; instance: string; online: boolean;
  version: string; last_seen_at: string | null; max_tasks: number; open_tasks: number; created_at: string };
```

## Runner API (`Authorization: Bearer slr_...`, header `X-Shiplog-Runner-Protocol: 1`)

Mounted outside the CSRF and session group, with its own rate limit (1200/min per IP) and a 4 MiB body limit. Answers are the bare `runnerapi` types, without the `{"data": ...}` envelope of the user API; errors are `{"error": "..."}`. Unknown JSON fields → 400. Bad or missing token → 401. Protocol mismatch → 426 with the message "runner protocol 1 expected, update the runner" or "update shiplog". Every handler checks that the task's `runner_id` is the caller; otherwise it answers 404.

**`POST /api/runner/poll`** (`runnerapi.PollRequest` → `PollResponse`)

1. Updates `last_seen_at`, `version`, `preview_url` and `max_tasks`. `preview_url` must be `http(s)://`, contain `{host}`, be at most 500 characters and have no user info, query or fragment; `max_tasks` must be 0..`runnerapi.MaxRunnerTasks` (100); `runner_version` at most 100 characters; otherwise 400.
2. Claims queued tasks of the runner's workspace while its open tasks are below `max_tasks`: `runner_id IS NULL AND state='queued' AND desired='running'`, oldest first, `FOR UPDATE SKIP LOCKED`.
3. Closes at once tasks with `desired='deleted' AND runner_id IS NULL`.
4. Answers with every task where `runner_id` = this runner and `state <> 'closed'`. If none has `generation > since` and nothing was claimed, it waits, checking every second, up to `PollWait` or until the request is cancelled, then answers anyway.

`preview_key` is decrypted for the answer. `approved_configs` lists the approved hashes of the task's project.

**`POST /api/runner/tasks/{id}/state`** (`StateReport` → 204)

- `state` must pass `ValidRunnerState`. Ignored (204) once the task is `closed`.
- `closed` is accepted only when `desired='deleted'`. It sets `closed_at`.
- `config` is upserted into `preview_configs` (body ≤ 64 KiB, sha256 checked against the body) and sets `tasks.config_sha256`.
- `events` (≤ `MaxEvents`, messages cut to 2000 bytes on a character boundary) are inserted. `config` of a task whose project was deleted is not stored.
- One transaction.

**`GET /api/runner/tasks/{id}/code`** streams the GitHub archive (`/repos/{repo}/tarball/{commit}`) using `workspaces.Service.GitHub(ctx, workspaceID, task.created_by)`. The runner never holds a GitHub token. The body is capped at 500 MiB; above that the stream is cut and the runner fails the task.

## Runner (`backend/cmd/shiplog-runner`, packages under `backend/internal/preview/`)

**Settings, all from the environment; the runner fails at start with a clear message if one is missing or bad:**

| Variable | Meaning |
|---|---|
| `SHIPLOG_URL` | API base URL |
| `SHIPLOG_RUNNER_TOKEN` | `slr_...` |
| `SHIPLOG_PREVIEW_URL` | template with `{host}` |
| `SHIPLOG_RUNNER_NAMESPACE` | where the runner pod runs; the code server is reached there |
| `SHIPLOG_RUNNER_SERVICE` | its Service name (default `shiplog-runner`) |
| `SHIPLOG_MAX_TASKS` | default 5 |
| `SHIPLOG_TASK_MEMORY_MIB` | namespace memory quota; default 4096 |
| `SHIPLOG_TASK_CPU_MILLI` | default 4000 |

Disk per task is fixed at 10 GiB (`Limits.DiskMiB`, split evenly between services) and pods at 20; neither is a setting yet.
| `SHIPLOG_DATA_DIR` | code cache; default `/var/lib/shiplog-runner` |
| `SHIPLOG_PROXY_ADDR` | default `:8080`, preview traffic |
| `SHIPLOG_CODE_ADDR` | default `:8081`, code downloads from task pods only |
| `SHIPLOG_HEALTH_ADDR` | default `:8082`, `/livez` and `/readyz` |
| `KUBECONFIG` | optional; in-cluster config otherwise |

**Loop.** At start, one poll with `max_tasks=0, since=0` learns the runner's `instance` (only the API knows it); then the runtime is built for that instance and runs `Runtime.CheckIsolation`. If it fails, the runner keeps polling with `max_tasks=0` and reports the reason in its log and `/readyz`. Then it polls forever, with a backoff of 1 s doubling to 30 s on errors. It reconciles every task in each answer, plus a full pass every 60 s. Each task is handled by one goroutine at a time (keyed lock); several tasks run in parallel, up to 4.

**Reconciling one task:**

| desired | Steps |
|---|---|
| `running` | 1. If `state` is `queued` or `preparing`: report `preparing`, download the code to `<data>/code/<task>.tar.gz` (skip if it exists and is complete), and find `.shiplog/preview.yml` inside (first path component stripped). Missing → `failed` "no .shiplog/preview.yml at <commit>". 2. Parse with `preview/config`. An error → `failed` with the line. 3. sha256 of the body not in `approved_configs` → `needs_approval` with `config`, then stop. 4. Build the `runtime.Spec` (values filled in), `Ensure`, report `starting`. 5. `Status`: all ready → `ready`. A problem → `failed` with it. Still starting past `ready_timeout` → `failed`. Otherwise check again in 5 s. |
| `deleted` | report `deleting`; `Delete` until gone (check every 3 s); delete the code file; report `closed` |

**Repair.** Every 5 minutes, `List(instance)`. A namespace whose task is in the latest poll answer is left alone. A namespace whose task is missing is logged as "unknown, not deleted" and exposed on `/readyz` details. The runner never deletes it.

**Code server (`SHIPLOG_CODE_ADDR`).** `GET /code/<task id>/<Derive(key,"code")>` serves the cached tarball. Any other path, or a wrong secret, gets 404 (constant-time compare). Only task pods reach it (network rule). `CodeURL` = `http://<service>.<runner ns>.svc:<port>/code/<id>/<secret>`.

**Proxy (`SHIPLOG_PROXY_ADDR`).**

1. The host's first label is looked up among `ready` or `starting` tasks: `PreviewHost` → (namespace, public service, port, key). Unknown → 404 page "No such preview".
2. `GET TicketPath?t=`: `CheckTicket`. Good → set cookie `CookieName` = `NewCookie(...)` (HttpOnly, Secure when the preview URL is https, SameSite=Lax, Path=/, host-only, Max-Age = `CookieTTL`) and redirect 303 to `/`. Bad → 403 page "This link has expired. Open the preview again from shiplog."
3. Any other request needs a good cookie, else 403 with the same page. The proxy's cookie is removed from the forwarded `Cookie` header.
4. Forward with `httputil.ReverseProxy` to `Runtime.Address(...)`. WebSockets pass through. `X-Forwarded-Host` and `X-Forwarded-Proto` are set. Response headers `Set-Cookie` with a `Domain` attribute wider than the host are dropped.

**Config (`preview/config`), 1a subset:**

```yaml
version: 1
image: node:22-alpine          # required in 1a (no default image yet)
services:
  web:                         # DNS label
    dir: frontend              # optional, inside the repo
    run: npm ci && npm run dev -- --host 0.0.0.0 --port 3000
    port: 3000                 # 1..65535
    public: true               # exactly one service
    ready: /                   # optional HTTP path
    ready_timeout: 300s        # optional, default 120s, max 900s
    memory: 1024               # MiB, optional, default 1024
    env:
      PUBLIC_URL: ${preview.url}
      API_URL: ${services.api.url}
      SECRET_KEY: ${random.secret_key}
```

- Strict YAML: the `yaml.v3` node tree is walked by hand, so unknown and duplicate keys, anchors and aliases are refused with their line. Every error is reported, sorted by line. Files over 64 KiB, empty files and several documents are refused.
- At most 8 services. `image` matches a normal image reference. `dir` must be clean and relative, with no `..`.
- Known but not yet supported keys (`prepare`, `data`, `checks`, `types`, a service `image`) → error `"<key>" is not supported yet`.
- Values in 1a: `${preview.url}`, `${preview.host}`, `${services.<name>.url}` (`http://<name>:<port>`), `${random.<name>}` = `Derive(key, "random."+name)`. Anything else is an error. `$${` writes a literal `${`.

**Config package API (fixed, so the runner loop and the parser are built in parallel):**

```go
package config // backend/internal/preview/config
type Config struct {
    Version  int
    Image    string
    Services []Service // sorted by Name
}
type Service struct {
    Name, Dir, Run string
    Port           int
    Public         bool
    Ready          string        // "" = TCP check
    ReadyTimeout   time.Duration // default 120s
    MemoryMiB      int           // default 1024
    Env            map[string]string // raw, may hold ${...}
}
// Parse checks the whole file; errors name the line: "preview.yml:12: ...".
func Parse(body []byte) (*Config, error)
type Values struct {
    PreviewURL, PreviewHost string
    Key []byte // task preview key, for ${random.*}
}
// Env returns each service's final environment (service name → env), every ${...} filled in.
func (c *Config) Env(v Values) (map[string]map[string]string, error)
// Path of the file inside the repo.
const Path = ".shiplog/preview.yml"
```

**Kubernetes runtime (`preview/runtime/kubernetes`), objects per task, all labelled:**

- **Namespace** `runtime.Namespace(...)`, labels plus `pod-security.kubernetes.io/enforce: restricted`.
- **ResourceQuota**: `limits.memory`, `limits.cpu`, `requests.*`, `pods: 20`, `services.loadbalancers: 0`, `services.nodeports: 0`, `persistentvolumeclaims: 0`.
- **LimitRange** with container defaults.
- **NetworkPolicy** `default`:
  - Ingress only from the same namespace and from the runner pods (namespace `SHIPLOG_RUNNER_NAMESPACE`, label `app.kubernetes.io/name=shiplog-runner`).
  - Egress to: kube-dns (`kube-system`, `k8s-app=kube-dns`, UDP and TCP 53); the runner pods on the code port; the same namespace; and `0.0.0.0/0` except `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `169.254.0.0/16`, `127.0.0.0/8`, `0.0.0.0/8`.
- **Per service, a Deployment** (1 replica, `Recreate`) and a ClusterIP **Service** named after the service.
  - Pod: `automountServiceAccountToken: false`, `enableServiceLinks: false`, `runAsNonRoot`, uid/gid/fsGroup 1000, `seccompProfile: RuntimeDefault`.
  - Every container: `allowPrivilegeEscalation: false`, `capabilities.drop: [ALL]`, requests and limits.
  - Volumes: emptyDir `code` (size limit), `home` (env `HOME=/home/sl`), and `tmp`.
  - Init container 1, `wait-for-rules`: the loop proven in 0.2b, against the Kubernetes API service address.
  - Init container 2, `code`: `busybox` downloads `CodeURL` and runs `tar xz --strip-components=1 -C /code`.
  - Main container: `sh -c <run>` in `/code/<dir>`. Readiness probe: HTTP `ready` or TCP port. Startup probe allows `ready_timeout`.
- Create with server-side apply (field manager `shiplog-runner`), so `Ensure` repeats safely.
- `Delete`: delete the namespace with foreground propagation; gone when Get returns NotFound.
- `CheckIsolation`: create `sl-<instance>-probe` with the same NetworkPolicy and one pod (created, not applied: the role has no pod patch) that tries the Kubernetes API service and must be refused, and must still reach kube-dns over TCP 53 (so a probe that cannot connect at all does not pass). Pass or fail, delete the namespace. Timeout 90 s.
- `New(client, Settings{Instance, RunnerNamespace, RunnerLabels, CodePort, Defaults, HelperImage})`. `Ensure` refuses a Spec of another instance, and removes this task's Deployments and Services whose service left the config.

**Install (`deploy/runner/`):**

- Namespace `shiplog-runner`.
- ServiceAccount; ClusterRole limited to the kinds above:
  - namespaces: get, list, watch, create, patch, delete
  - resourcequotas, limitranges, networkpolicies, services, deployments: get, list, create, patch, delete
  - pods: get, list, create, delete
  - pods/log: get
- **ValidatingAdmissionPolicy** with its binding. Requests from that ServiceAccount are refused unless the namespace (or, for Namespace objects, the name) starts with `sl-<instance>-`. The instance is read from ConfigMap `shiplog-runner/shiplog-runner-instance` (key `instance`), which the runner cannot change; without it every runner write is refused. The runner's namespaces must also carry Pod Security `restricted`, and its Services must be ClusterIP.
- The runner Deployment: non-root, read-only root filesystem, PVC or emptyDir for the data folder.
- A Service with ports 8080 and 8081, and an example wildcard Ingress for 8080. A NetworkPolicy admits 8081 only from namespaces labelled `app.kubernetes.io/managed-by=shiplog-runner` (the runtime labels every task namespace so).
- Settings: Secret `shiplog-runner` (`SHIPLOG_RUNNER_TOKEN`) and ConfigMap `shiplog-runner` (`SHIPLOG_URL`, `SHIPLOG_PREVIEW_URL`, optional limits); install with `kubectl apply -k deploy/runner`.
- `deploy/runner/README.md` with the steps.

**CI.** A job starts k3s (k3d) in GitHub Actions and runs `go test -tags=cluster ./internal/preview/...` against it. These tests:

- create a task namespace,
- check the hardening is refused when broken (Pod Security),
- check that network rules block the Kubernetes API and allow the internet,
- check that the admission policy refuses the runner's ServiceAccount outside its prefix,
- delete and confirm nothing is left.

## Dashboard (`frontend/app/(app)/tasks/`, settings `runners`)

- Nav entry **Tasks** with the `Rocket` icon, after Projects.
- `/tasks`: list (state badge, project, repo@ref, number, created). Empty state with a **Start preview** button, and a link to set up a runner if none exists.
- **Start preview** dialog: project → repo (that project's repos) → branch (text field, default the repo's default branch) → title. It sends no `Idempotency-Key` yet (kit `apiAction` takes no headers); the form blocks double submits.
- `/tasks/[id]`: header (title, state, repo@ref, short commit), the **Open preview** button (calls `/open`, then opens the URL in a new tab), detail text, and the event timeline. It refreshes every 3 s while not `closed`.
  - With `needs_approval`, the config body is shown read-only with **Approve and run** for owners and admins. Members see "Waiting for an admin to approve".
  - **Delete**, with a confirmation.
- `/settings/runners`:
  - The list, with online state and open tasks.
  - **Add runner** shows the token once, with copy, and the install commands from `deploy/runner/README.md`.
  - Delete.
- Every screen has loading, empty and error states, works at 375 px and in light and dark mode, and uses the existing tokens and components.
