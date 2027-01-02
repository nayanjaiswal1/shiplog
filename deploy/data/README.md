# shiplog data servers

One Postgres and one MinIO, shared by every preview of every runner in the cluster. The runner
logs in to them as administrator and gives each task its own database, login, bucket and
bucket login; a task never sees another task's data (`docs/tasks/security.md`). Install them
only if your projects use `data.postgres` or `data.minio`.

What you get, in namespace `shiplog-data` (Pod Security `restricted`):

| Server | Address inside the cluster | Disk |
|---|---|---|
| Postgres 17 (`pg_stat_statements` preloaded, 400 connections) | `postgres.shiplog-data.svc:5432` | 20 Gi |
| MinIO (S3 API only, no console) | `minio.shiplog-data.svc:9000` | 20 Gi |

Only the `shiplog-runner` namespace and preview namespaces (labelled
`app.kubernetes.io/managed-by=shiplog-runner`) can reach them, on those two ports. The runner's
NetworkPolicy for each task allows the same two ports, toward pods labelled
`app.kubernetes.io/part-of=shiplog-data` in this namespace.

## 1. Secrets

Make two long random values and keep them in your password manager. Never commit them.

```sh
kubectl apply -f deploy/data/namespace.yaml

kubectl -n shiplog-data create secret generic shiplog-data-postgres \
  --from-literal=POSTGRES_PASSWORD="$(openssl rand -hex 32)"

kubectl -n shiplog-data create secret generic shiplog-data-minio \
  --from-literal=MINIO_ROOT_USER=shiplog-admin \
  --from-literal=MINIO_ROOT_PASSWORD="$(openssl rand -hex 20)"
```

The Postgres password is read only when the volume is first set up; changing the Secret later
does not change it (use `ALTER ROLE postgres PASSWORD ...` and then update both Secrets).

## 2. Install

```sh
kubectl apply -k deploy/data
kubectl -n shiplog-data rollout status statefulset/postgres statefulset/minio
```

## 3. The runner's Secret

The runner reads its data settings from Secret `shiplog-runner-data` in namespace
`shiplog-runner` (optional: without it the runner has no shared data servers, and tasks whose
config asks for one fail with a message saying so).

```sh
PG_PASSWORD=$(kubectl -n shiplog-data get secret shiplog-data-postgres -o jsonpath='{.data.POSTGRES_PASSWORD}' | base64 -d)
MINIO_USER=$(kubectl -n shiplog-data get secret shiplog-data-minio -o jsonpath='{.data.MINIO_ROOT_USER}' | base64 -d)
MINIO_PASSWORD=$(kubectl -n shiplog-data get secret shiplog-data-minio -o jsonpath='{.data.MINIO_ROOT_PASSWORD}' | base64 -d)

kubectl -n shiplog-runner create secret generic shiplog-runner-data \
  --from-literal=SHIPLOG_POSTGRES_ADMIN_URL="postgres://postgres:${PG_PASSWORD}@postgres.shiplog-data.svc:5432/postgres?sslmode=disable" \
  --from-literal=SHIPLOG_MINIO_URL=http://minio.shiplog-data.svc:9000 \
  --from-literal=SHIPLOG_MINIO_ACCESS_KEY="${MINIO_USER}" \
  --from-literal=SHIPLOG_MINIO_SECRET_KEY="${MINIO_PASSWORD}"

kubectl -n shiplog-runner rollout restart deployment/shiplog-runner
```

The password is hex, so it needs no escaping in the URL. At start the runner checks that the
Postgres login is a superuser and revokes `CONNECT` on `postgres` and `template1` from
`PUBLIC`, so task logins cannot open them. Traffic stays inside the cluster and is not
encrypted (`sslmode=disable`, `http`); the NetworkPolicy above is what keeps others out.

## What the runner makes

| Thing | Name |
|---|---|
| Task database and its login | `sl_<instance>_<task id without dashes>` |
| Project template database and its (temporary) login | `sl_<instance>_t_<20 hex>` |
| Task bucket and its policy | `sl-<instance>-<task id without dashes>` |
| Task MinIO login | `sl<instance><first 10 hex of the task id>` |

The runner deletes them with the task, and drops templates unused for 7 days. It never
touches names of another instance, so several runners can share these servers.

## MinIO image

The image is pinned by release tag in `minio.yaml` (owner decision of 2026-12-23). It is the
last free community image: MinIO stopped publishing images in late 2025, and newer releases
exist only as source. So this image gets no more security fixes.

That is acceptable because MinIO is never reachable from outside the cluster. Its Service is
`ClusterIP`, there is no Ingress, the console is off (`MINIO_BROWSER=off`), and
`networkpolicy.yaml` lets in only the `shiplog-runner` namespace and preview namespaces, on
port 9000. Keep it that way: do not expose MinIO with an Ingress, a `NodePort` or a
`LoadBalancer`.

To move off it, use an image built from MinIO source, or another S3 server that also supports
the MinIO admin API for users and policies (the runner makes one login and one policy per
task with it). Change the tag in `minio.yaml` and run the MinIO cluster test.

Postgres is pinned to a 17.x patch tag in `postgres.yaml`; move it to the latest 17.x when you
upgrade. A data volume made by Postgres 16 does not start on 17: delete the PVC (previews make
their data again) or run `pg_upgrade`.

## Backups

None: previews hold made-up seed data that every task can make again from its template. Losing
the volumes loses running previews' data only.
