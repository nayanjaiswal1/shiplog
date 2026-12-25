# Run a project preview from a config file

Status: draft, waiting for approval. Milestone 1 of the [roadmap](../../../docs/tasks/roadmap.md).

## Why

Everything else depends on one thing: an existing full-stack project starting in containers from a small config file, with a link that opens and a delete that leaves nothing behind. If MindForge cannot do this well, the plan has to change, so it comes first and stays small.

## What changes

- New program `shiplog-runner`:

| Command | Does |
|---|---|
| `serve` | Runs the proxy and the repair loop |
| `up <repo-folder> [--name x]` | Starts a preview and prints its link |
| `ls` | Lists previews: state, link, memory, age |
| `logs <name> [service]` | Shows logs |
| `rm <name>` | Deletes everything the preview created |
| `doctor` | Checks the cluster, rights, memory, disk, network rules, leftovers |

- Reads and checks `.shiplog/preview.yml` ([format](../../../docs/tasks/config.md))
- Creates a database, a bucket and a Redis for each preview
- One namespace for each preview, with limits and network rules
- Proxy inside the runner, behind one wildcard ingress
- A MindForge config, kept as a test example here until it is accepted into that repo

What it looks like (example, not real output):

```
$ shiplog-runner up ../mindforge --name demo
config     ok, 2 services, postgres 17, redis 7, minio
namespace  created, limits and network rules confirmed
prepare    done
data       database, bucket, redis created
backend    ready
frontend   ready
http://demo.<preview domain>
```

## Not included

One-command Docker install (milestone 7), AI agents, GitHub, templates, sleep, waiting workspaces, UI-only previews, shared backends, config approval (you run it on your own folder), and the shared-or-new rules: each preview uses the shared Postgres and MinIO and its own Redis.

## Effect on shiplog

New code only. No database migration. The API, web app and existing deployment do not change.

## Needs

- A k3s or other Kubernetes cluster that enforces network policies. The first one is a test k3s machine ([details](design.md#where-milestone-1-runs)).
- An admin of that cluster to install the runner and its limited role once
- A read-only token for the private `kit` packages
- Room for one or two MindForge previews, about 4 to 8 GB of memory
