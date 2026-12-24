# Design

Follows [docs/tasks/design.md](../../../docs/tasks/design.md). Only what is specific to this change is here.

## Code

| Package | Job |
|---|---|
| `backend/cmd/shiplog-runner` | commands and output |
| `backend/internal/preview/config` | read and check the file, fill in `${...}` |
| `backend/internal/preview/runtime` | Kubernetes: namespaces, limits, network rules, pods, volumes, labels |
| `backend/internal/preview/data` | Postgres, Redis, MinIO |
| `backend/internal/preview/proxy` | host name → container |
| `backend/internal/preview/ledger` | record of what was created, delete, repair |

No interfaces yet, except where a test needs a fake. They are extracted when the second provider arrives; the shapes in the main design are the target.

## What `up` does

1. Read and check the config. Stop here on any error.
2. Check memory and that the name is free.
3. Write the preview's record.
4. Create the namespace with its quota, default limits, Pod Security level and network rules. Confirm from a test pod that blocked addresses are blocked.
5. Create the volume and copy the code in.
6. Run `prepare` as a job. Only this job gets the package token; it is deleted afterwards.
7. Make sure shared Postgres and MinIO run. Create database, login, bucket and Redis.
8. Run `migrate` and `seed` directly on the preview's database. Template databases come in milestone 3.
9. Start services in dependency order and wait for each.
10. Open the route and print the link.

Each created thing is recorded before it is made. A failure stops the steps and leaves the rest for `rm`.

## Decisions

| Decision | Reason | Given up |
|---|---|---|
| Copy the code into a volume, using git's own file list | Never changes the user's folder; ignored files such as `.env` stay out; avoids slow file sharing and missed reload events on Windows and macOS | Edits in the user's editor do not show. Not needed: the agent edits inside. |
| The runner runs as a pod | It can reach every preview's services, and needs no open port on them | The runner needs its own image, and a role installed by an admin |
| The command line reaches the runner through `kubectl port-forward` | No public control address | You need cluster access in this milestone; the dashboard replaces it in milestone 4 |
| The command line sends requests to the running `serve` | One process owns the record, so two commands cannot conflict | `serve` must be running; `up` says so if it is not |
| Record in a JSON file on the runner's volume, replaced in one step | No database needed yet | Moves to `task_resources` in milestone 4 |
| Official Kubernetes Go client | Typed errors, watches, exec and logs | A large dependency, used only by the runner program |
| Ready-made images only | Building images inside the cluster needs one more tool | Projects with their own Dockerfile wait for milestone 6 |
| Shared Postgres and MinIO start on first use and stay after `rm` | Next `up` is faster | About 200 MB, to be measured; `doctor` shows them |
| Shared servers' admin passwords are random and stay on the runner's volume | Nothing to configure | Losing the volume means recreating them |

## To find out while building

| # | Question | If the answer is bad |
|---|---|---|
| 1 | Does k3s block private addresses, the server's own address and Tailscale addresses, from the pod's first moment? | A waiting step in each pod and a firewall rule on the server. If still open, stop and rethink. |
| 2 | How long do the first and later starts take, and how much memory do one and two previews use? | Move project images earlier; make UI-only previews the normal choice |
| 3 | Can an admission policy keep the runner inside its own namespaces? | Create a fixed set of namespaces by hand and give the runner rights only there |
| 4 | Does live reload work through the proxy and the volume for Next.js and air? | Polling, as MindForge's air config already does |
| 5 | Which MindForge pages need Piston, the lab proxy or course content? | List them as known gaps; none is needed to prove this milestone |
| 6 | Open points in the [MindForge example](../../../docs/tasks/config.md#what-we-know-and-what-to-confirm) | Fix the example |

Questions 1 and 2 decide the go or no-go, so they are answered first.

## Where milestone 1 runs

On a test k3s machine. Checked on 2026-12-21, read only: k3s 1.36.3, 4 CPUs, 11.7 GB of memory with about 5.7 GB available, 69 GB of free disk. What runs inside k3s was not checked, because reading it needs admin rights there.

- **The first try** uses one temporary namespace, `shiplog-test`, limited to 4 GB in total, with its own small Postgres, Redis and MinIO. No runner and no cluster-wide role is installed. The namespace is deleted at the end.
- The existing `dev` namespace, the `dv` script and the real apps are not changed.
- 4 GB may be too little for two MindForge previews together. The second one is tried only if the first leaves room.
- The laptop's `docker` command is connected to another server with about 1 GB of memory. Nothing of this change may be created there.

## Measured: network blocking on k3s, 2026-12-21

Small test pods in a temporary namespace on the test k3s machine, deleted afterwards. A pod without rules reached every target below, so "blocked" is a real result.

| Target | With the rules |
|---|---|
| Public internet, DNS | works |
| The server: SSH, Kubernetes API, web, kubelet | blocked |
| Kubernetes API service, another app's Postgres, Tailscale, router | blocked |
| IPv6 | pods have none there, so not tested |

**The rules start late.** Three new pods could still reach another app's database on their first 2, 3 and 6 tries, about 0.1 seconds apart. So the waiting step is required: a first container in each pod tries a known address inside the cluster and lets the real containers start only when it has been blocked several times in a row. Pods restarted by wake-up need it too.

**The fix works** (2026-12-22, six pods). A first container tried the Kubernetes API address every 0.1 seconds and finished after it had been refused 5 times in a row, after 7 to 14 tries (about 1 to 2 seconds). The real container then reached the other app's database 0 times in 15 tries, and the internet still worked. This adds about 1 to 2 seconds to each start.

## Testing

- Unit: config and value filling.
- Real cluster, behind a build tag, with a small k3s in CI: every scenario in the spec, using a tiny sample app so that CI is quick.
- MindForge: by script on the development machine, not in CI, because it is private and large.
- "Killed at any point": the test stops the runner after each recorded step in turn, then runs `rm` and looks for leftovers.
