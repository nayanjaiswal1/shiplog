# shiplog-runner

The runner runs live previews in your own Kubernetes cluster. It calls the shiplog API with
its own token; the API never calls it. Each preview gets a namespace named
`sl-<instance>-<task>`, and a cluster admission policy stops the runner from changing anything
outside those namespaces.

You need:

- Kubernetes 1.30 or later (k3s, k3d, EKS, GKE, ...), with `kubectl` as a cluster admin.
- A network plugin that enforces NetworkPolicy (k3s does by default). The runner checks this at
  start and takes no tasks if it is not enforced.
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
`SHIPLOG_CODE_CACHE_MIB` (default 6144, at least 3048), `SHIPLOG_DEFAULT_IMAGE` and
`SHIPLOG_DATA_NAMESPACE` (both below). After a change, run
`kubectl -n shiplog-runner rollout restart deploy/shiplog-runner`.

`SHIPLOG_PREVIEW_URL` must put `{host}` as the first label of the host name and nowhere else
(`https://{host}.preview.example.com`): the runner's proxy finds a preview by that label.

Each open preview keeps its code archive (up to 500 MiB) in the runner's data volume, an
`emptyDir` of 8 GiB in `runner.yaml`, and so does each prepared archive (the result of a
config's `prepare`, up to 2 GiB; one per project and base-branch state, shared by its
previews, or one per preview on any other branch). The runner starts a download only while one
more archive fits in `SHIPLOG_CODE_CACHE_MIB`; a preview waits in "preparing" otherwise. For
many previews of large repos, raise `SHIPLOG_CODE_CACHE_MIB` and the volume's `sizeLimit` above
it together, or the kubelet evicts the runner when the volume fills. Shared prepared archives
unused for 7 days are deleted; a runner restart empties the volume and they are built again.

### Default image

A `preview.yml` without `image` runs its services, `prepare` and database template in
`SHIPLOG_DEFAULT_IMAGE`, by default `ghcr.io/nayanjaiswal1/shiplog-toolchain:main`
(`deploy/toolchain/Dockerfile`: Go, Node 22, Bun, Python 3, git, `psql`, curl). The runner also
uses it for the step that sends a `prepare` result back, so it must have `sh`, `tar`, `gzip`
and `curl`. Pin a `sha-<commit>` tag for repeatable previews.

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
until the checks pass; `/readyz` shows why under `data_servers`. A config asking for a server
the runner does not have fails with a message naming the setting, and `data.postgres.version`
must match the server's major version.

Task pods reach the data servers through an egress rule to pods labelled
`app.kubernetes.io/part-of=shiplog-data` in the namespace `SHIPLOG_DATA_NAMESPACE` (default
`shiplog-data`), on ports 5432 and 9000 only. Set `SHIPLOG_DATA_NAMESPACE` to an empty value
to drop that rule when you run no data servers.

The runner never deletes databases, buckets or logins of previews shiplog does not list; it
shows them under `unknown_data` on `/readyz`.

## 3. Install

```sh
kubectl apply -k deploy/runner
```

This applies the namespace, the ServiceAccount with its roles (cluster-wide only namespaces;
everything else through a RoleBinding the runner creates in each preview namespace), the
admission policy, the
runner Deployment, its Service (8080 previews, 8081 code downloads for task pods) and a
NetworkPolicy. To pin a release instead of `main`, set the tag in a kustomize overlay:

```yaml
# kustomization.yaml in your own folder
resources: [<path to>/deploy/runner]
images:
  - { name: ghcr.io/nayanjaiswal1/shiplog-runner, newTag: sha-<commit> }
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

## Remove

Delete the runner's previews in shiplog first (the runner removes their namespaces), then:

```sh
kubectl delete -k deploy/runner
kubectl delete -f deploy/runner/ingress.example.yaml
```

The runner never deletes a namespace it does not know about. Leftovers, if any, are listed by
`kubectl get ns -l app.kubernetes.io/managed-by=shiplog-runner`.
