# shiplog-runner

For one machine without a cluster, `deploy/local/install.sh` installs shiplog and this runner
in a local k3s in one step ([docs/install.md](../../docs/install.md)); its overlay is
`deploy/local/runner`. This page is for your own cluster.

The runner runs live previews in your own Kubernetes cluster. It calls the shiplog API with
its own token; the API never calls it. Each preview gets a namespace named
`sl-<instance>-<task>`, and a cluster admission policy stops the runner from changing anything
outside those namespaces.

You need:

- Kubernetes 1.30 or later (k3s, k3d, EKS, GKE, ...), with `kubectl` as a cluster admin.
- A network plugin that enforces NetworkPolicy (k3s does by default). The runner checks this at
  start and takes no tasks if it is not enforced.
- A process limit per pod on every node (the kubelet's `podPidsLimit`, or k3s
  `--kubelet-arg=pod-max-pids=4096`). Kubernetes has no per-pod setting for it, so without one a
  task that starts processes in a loop can use up the node's process table. The local install
  sets it.
- An Ingress controller, and a wildcard DNS name for preview links (or nip.io, see step 4).
- shiplog's API reachable from the cluster.

## 1. Create the runner in shiplog

Settings → Runners → **Add runner**. Note two values, shown once:

- the token, `slr_...`
- the instance, 8 lower-case letters and digits (also shown in the runner list)

## 2. Settings and secret

```sh
kubectl apply -f deploy/runner/namespace.yaml

# The token. Never commit it.
kubectl -n shiplog-runner create secret generic shiplog-runner \
  --from-literal=SHIPLOG_RUNNER_TOKEN='slr_...'

# Where shiplog is, and the preview link template ({host} is replaced per preview).
kubectl -n shiplog-runner create configmap shiplog-runner \
  --from-literal=SHIPLOG_URL='https://shiplog.example.com' \
  --from-literal=SHIPLOG_PREVIEW_URL='https://{host}.preview.example.com'

# The instance from step 1. The admission policy reads it; the runner cannot change it.
kubectl -n shiplog-runner create configmap shiplog-runner-instance \
  --from-literal=instance='<instance>'
```

Optional settings go into the `shiplog-runner` ConfigMap too: `SHIPLOG_MAX_TASKS` (default 5),
`SHIPLOG_TASK_MEMORY_MIB` (default 4096), `SHIPLOG_TASK_CPU_MILLI` (default 4000),
`SHIPLOG_CODE_CACHE_MIB` (default 6144, at least 3048), `SHIPLOG_DEFAULT_IMAGE`,
`SHIPLOG_DATA_NAMESPACE`, the data container images and the coding agent settings (all
below), and `SHIPLOG_MAX_MEMORY_MIB` (default 0, no limit): the memory all tasks of this
runner may use together; shiplog hands out no task whose memory setting would go over it. Each
task's own memory and disk come from its settings in shiplog (`SHIPLOG_TASK_MEMORY_MIB` is
the default shiplog is told about). After a change, run
`kubectl -n shiplog-runner rollout restart deploy/shiplog-runner`.

`SHIPLOG_PREVIEW_URL` must put `{host}` as the first label of the host name and nowhere else
(`https://{host}.preview.example.com`): the runner's proxy finds a preview by that label.

Each open preview keeps its code archive (up to 500 MiB) in the runner's data volume, an
`emptyDir` in `runner.yaml`, and so does each prepared archive (the result of a

config's `prepare`, up to 2 GiB; one per project and base-branch state, shared by its
previews, or one per preview on any other branch), and the bare repo cache (below) uses
`SHIPLOG_REPO_CACHE_MIB` of it, so `runner.yaml` gives it 12 GiB. The runner starts a download only while one
more archive fits in `SHIPLOG_CODE_CACHE_MIB`; a preview waits in "preparing" otherwise. For
many previews of large repos, raise `SHIPLOG_CODE_CACHE_MIB` and the volume's `sizeLimit` above
it together, or the kubelet evicts the runner when the volume fills. Shared prepared archives
unused for 7 days are deleted; a runner restart empties the volume and they are built again.

### Default image

A `preview.yml` without `image` runs its services, `prepare` and database template in
`SHIPLOG_DEFAULT_IMAGE`, by default `ghcr.io/nayanjaiswal1/shiplog-toolchain:main`
(`deploy/toolchain/Dockerfile`: Go, Node 22, Bun, Python 3, git, `psql`, curl). The runner also
uses it for the step that sends a `prepare` result back, so it must have `sh`, `tar`, `gzip`
and `curl`. Pin a `sha-<short>` tag for repeatable previews.

### Data servers (optional)

`data.postgres` and `data.minio` in a `preview.yml` use one shared Postgres and one shared
MinIO, installed with `deploy/data` (see its README). Each preview gets its own database and
login, copied from a template the runner builds once per project, and its own bucket and
login; the runner deletes them with the preview. `data.redis` needs no server: it runs inside
the preview.

Give the runner the administrator logins in the `shiplog-runner-data` Secret (never commit it):

```sh
kubectl -n shiplog-runner create secret generic shiplog-runner-data \
  --from-literal=SHIPLOG_POSTGRES_ADMIN_URL='postgres://postgres:<password>@postgres.shiplog-data.svc:5432/postgres?sslmode=disable' \
  --from-literal=SHIPLOG_MINIO_URL='http://minio.shiplog-data.svc:9000' \
  --from-literal=SHIPLOG_MINIO_ACCESS_KEY='<MINIO_ROOT_USER>' \
  --from-literal=SHIPLOG_MINIO_SECRET_KEY='<MINIO_ROOT_PASSWORD>'
kubectl -n shiplog-runner rollout restart deploy/shiplog-runner
```

Either server may be left out. At start the runner checks each one it has (a superuser login
for Postgres, a working admin login for MinIO) and, like the isolation check, takes no tasks
until the checks pass; `/readyz` shows why under `data_servers`. It tells shiplog on each poll
which servers it has, the Postgres major version and its installable extensions.

Each task chooses, per server, shared or container (task settings, "auto" by default). Auto
uses the shared server when the runner has it and it fits the config (version, extensions),
and a container inside the task otherwise; the task page shows the choice and why. A
container runs in the task's namespace, counted in its memory (Postgres 512 MiB, MinIO 256
MiB), with no volume: its data lives as long as the pod.

| Setting | Default | Meaning |
|---|---|---|
| `SHIPLOG_POSTGRES_IMAGE` | `postgres:{version}-bookworm` | a task's Postgres container; `{version}` is `data.postgres.version` and must appear |
| `SHIPLOG_MINIO_IMAGE` | `quay.io/minio/minio:RELEASE.2025-04-22T22-12-26Z` | a task's MinIO container |

Task pods reach the data servers through an egress rule to pods labelled
`app.kubernetes.io/part-of=shiplog-data` in the namespace `SHIPLOG_DATA_NAMESPACE` (default
`shiplog-data`), on ports 5432 and 9000 only. Set `SHIPLOG_DATA_NAMESPACE` to an empty value
to drop that rule when you run no data servers.

The runner records each namespace, shared database, bucket and login in a cleanup ledger
(`ledger.json` in its data volume) before it creates it, and reports the records to shiplog.
It never deletes a namespace, database, bucket or login of a task shiplog does not list: it
sends them to shiplog as leftovers on every poll and shows them under `leftovers` on
`/readyz`.

### Coding agents

A task with a prompt gets one more container, `shiplog-agent`, beside its services: the image
`SHIPLOG_AGENT_IMAGE` (default `ghcr.io/nayanjaiswal1/shiplog-agent:main`, built from
`deploy/agent/Dockerfile`: the toolchain plus a pinned Claude Code CLI). It shares the task's
code volume with the services, so dev servers reload on its edits, and keeps its home there,
so the CLI's sessions survive restarts. For each message the runner runs one `claude -p` in it.

The model key never enters the container. The runner fetches the key from shiplog when a turn
starts, keeps it in memory only, and gives the CLI its **model gateway** address and a pass
valid for that one turn. The gateway (`SHIPLOG_GATEWAY_ADDR`, default `:8083`, reached by task
pods only) swaps the pass for the key, forwards only the provider's message endpoints, applies
the key's limits (models, requests per minute, tokens per task and per day) and reports the
tokens used every 10 seconds. Stopping a task or pausing its key revokes the pass, which cuts
requests in flight at once, then ends the CLI.

| Setting | Default | Meaning |
|---|---|---|
| `SHIPLOG_GATEWAY_ADDR` | `:8083` | the gateway's listener; keep the port in `runner.yaml` (container, Service, NetworkPolicy) in step |
| `SHIPLOG_AGENT_IMAGE` | `ghcr.io/nayanjaiswal1/shiplog-agent:main` | the agent container's image; pin a `sha-<short>` tag for repeatable runs |
| `SHIPLOG_AGENT_MEMORY_MIB` | 1536 | the agent container's memory, counted in `SHIPLOG_TASK_MEMORY_MIB` |
| `SHIPLOG_TURN_TIMEOUT` | `60m` | the longest one message may run, at most `4h`; the message then fails |
| `SHIPLOG_STORAGE_CLASS` | cluster default | storage class of each task's code volume |

The CLI's telemetry, error reports and auto-update are turned off, so its only model traffic
goes through the gateway.

### Pushes and pull requests

Before a task's first turn the runner makes `/code` a git repository (branch `shiplog`, tag
`shiplog-base` on the code as fetched) and commits what each turn leaves. The agent may commit
too, but never holds a GitHub token. When someone asks to push, the runner commits what is
left, bundles the history (at most 500 MiB, kept in the code cache) and runs a **push Job**,
`push-<id>`, in the task's namespace: the default image (it needs `sh`, `git` and `curl`), no
code volume, 256 MiB within fixed headroom of the task's quota (the services keep running), at
most 10 minutes. The Job downloads the bundle from the runner's code server with a per-push
secret, replays the work onto the base commit, and pushes to the task's branch, never forced.
Its token, scoped to the one repository for one hour, is fetched from shiplog for that push
only, lives only in the Job's Secret, and is revoked when the Job ends; the Job, its Secret and
the bundle are then deleted. Shiplog then opens the pull request.

The project's GitHub App needs **Contents: write** and **Pull requests: write** on the repository
(a missing permission fails the push with "permission"). GitHub refuses changes under
`.github/workflows/` from an App without **Workflows: write**; such a push fails with the file
names. A fork PR's preview never gets project secrets.

### Fast start and sleep

A preview with no page load for its idle time (the task's `idle_minutes` setting, default 30)
goes to sleep: its code services are scaled to zero, while its data containers, code volume and
agent work stay. It never sleeps while a message, a push or a Job runs. Opening the link shows
a "Waking up" page that reloads by itself; a queued message, a push or a request through a UI
task's backend route wakes it too. Live-reload connections (WebSockets, event streams, Vite's
ping) neither count as a visit nor wake it, so a forgotten tab does not keep it up.

The runner keeps a bare clone of each repo it serves under `<SHIPLOG_DATA_DIR>/repos` and
fetches only new objects for each preview, with a read-only token shiplog hands out for one
fetch (it reaches `git` only through the environment). Fork PRs never use it; without the
GitHub App, or when a fetch fails, the code comes from GitHub's archive as before and the
preview's timeline says why.

For projects with agent tasks in the last day the runner keeps waiting workspaces: a namespace
with the base branch's code (and its project image) unpacked and the agent container started,
holding no secret, key or data. A new agent task on the base branch takes one and starts in
seconds. They are the first thing deleted when memory is short, and one the runner does not
hold (after a restart) is deleted at once. Project images older than `SHIPLOG_IMAGE_MAX_AGE`
are rebuilt in the background; the old one stays in use until the new one passes its checks.

| Setting | Default | Meaning |
|---|---|---|
| `SHIPLOG_REPO_CACHE_MIB` | 4096 | the bare repo cache's size, at least 256; least recently used repos go first. It shares the data volume with `SHIPLOG_CODE_CACHE_MIB`: keep the two below its `sizeLimit` |
| `SHIPLOG_POOL_SIZE` | 1 | waiting workspaces per project, 0 (off) to 3 |
| `SHIPLOG_POOL_MAX` | 4 | waiting workspaces in all, 0 to 20; each counts `SHIPLOG_AGENT_MEMORY_MIB` against `SHIPLOG_MAX_MEMORY_MIB` |
| `SHIPLOG_IMAGE_MAX_AGE` | `168h` | a project image older than this is rebuilt, at least `1h` |

## 3. Install

```sh
kubectl apply -k deploy/runner
```

This applies the namespace, the ServiceAccount with its roles (cluster-wide only namespaces;
everything else through a RoleBinding the runner creates in each preview namespace), the
admission policy, the
runner Deployment, its Service (8080 previews, 8081 code downloads and 8083 the model gateway,
both for task pods only) and a NetworkPolicy. To pin a release instead of `main`, set the tag in a kustomize overlay:

```yaml
# kustomization.yaml in your own folder
resources: [<path to>/deploy/runner]
images:
  - { name: ghcr.io/nayanjaiswal1/shiplog-runner, newTag: sha-<short> }
```

## 4. Preview links

All preview hosts go to the runner's port 8080 through one wildcard Ingress. Edit
`deploy/runner/ingress.example.yaml`, then apply it:

- **With a domain:** a DNS record `*.preview.example.com` pointing at your ingress, a wildcard
  certificate (cert-manager with a DNS-01 issuer), and
  `SHIPLOG_PREVIEW_URL=https://{host}.preview.example.com`.
- **Without a domain** (private network, home lab): nip.io resolves `<anything>.<ip>.nip.io`
  to `<ip>`. Use host `*.192.168.1.10.nip.io` (your ingress IP), remove the `tls` block and
  the cert-manager annotation, and set `SHIPLOG_PREVIEW_URL=http://{host}.192.168.1.10.nip.io`.
  nip.io sees the names you look up; links are plain HTTP.

```sh
kubectl apply -f deploy/runner/ingress.example.yaml
```

## 5. Check

```sh
kubectl -n shiplog-runner rollout status deploy/shiplog-runner --timeout=180s
kubectl -n shiplog-runner logs deploy/shiplog-runner
```

The runner shows as online in Settings → Runners within a minute. If the pod stays not ready,
its log says why; the usual cause is the isolation check (the network plugin does not enforce
NetworkPolicy), or a missing `shiplog-runner-instance` ConfigMap, which makes the admission
policy refuse everything the runner does.

To prove the admission policy holds, run this as a cluster admin. It acts as the runner's
ServiceAccount (`kubectl --as`), checks that changes outside `sl-<instance>-` are refused and
inside are allowed, and removes what it created. CI runs the same script.

```sh
deploy/runner/check-policy.sh <instance>
```

## Many machines

One runner serves one cluster: add servers to the cluster and Kubernetes places the pods. For
more clusters, install one runner in each (a Docker runner, one per machine, is not built
yet). Each runner has its own:

- token and `instance` (step 1; never reuse them between runners),
- preview domain in `SHIPLOG_PREVIEW_URL`, such as `https://{host}.m2.preview.example.com`,
  with its own wildcard DNS record and certificate, so a preview link reaches the runner that
  runs it without a central router,
- shared data servers (`SHIPLOG_DATA_NAMESPACE` and the data settings above).

There are two kinds of runner:

- **Workspace runners** (the default) take only their workspace's tasks. Owners and admins
  add them.
- **Install runners** ("Shared by every workspace" when adding) take tasks of every workspace
  that allows them (Settings → Task limits → "Use the install's shared runners", on by default).
  Only install admins, the GitHub accounts whose numeric ids are in the API's `SHIPLOG_INSTALL_ADMINS` (`https://api.github.com/users/<login>` shows the id), can add, edit
  or delete them.

Labels (such as `gpu` or `eu`) are set on each runner in Settings → Runners. A task's
`settings.labels` pick runners: a runner takes the task only when it has every one of them. A
task without labels fits any runner it may use.

To remove a machine without breaking previews:

1. Settings → Runners → **Stop new tasks** on it. It keeps running its tasks but claims no new
   ones.
2. Wait for its tasks to finish, or delete them in shiplog (the runner removes their
   namespaces).
3. Delete the runner in Settings → Runners, then uninstall it as in "Remove" below.

## Remove

Delete the runner's previews in shiplog first (the runner removes their namespaces), then:

```sh
kubectl delete -k deploy/runner
kubectl delete -f deploy/runner/ingress.example.yaml
```

The runner never deletes a namespace it does not know about, except a waiting workspace (which
holds no data). Leftovers, if any, are listed by
`kubectl get ns -l app.kubernetes.io/managed-by=shiplog-runner`.
