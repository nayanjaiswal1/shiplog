# Contracts for milestone 1b (data and MindForge)

Every piece of 1b is built against this file and against the 1a contract ([run-project-preview/contracts.md](../run-project-preview/contracts.md)), which still holds where this file does not change it. Code that disagrees with this file is wrong; change this file first, in the same PR, and say why.

Already written and fixed (read them; do not change their meaning without changing this file):

| File | What |
|---|---|
| `backend/internal/store/migrations/011_project_secrets.sql` | table `project_secrets`; the only schema change of 1b |
| `backend/internal/runnerapi/protocol.go` | `Task.Ref`, `Task.Project`, `Task.BaseBranch`, `PathSecrets`, `SecretsRequest`, `SecretsResponse`, `MaxSecrets`, `MaxSecretValue`, `ValidSecretName` |
| `backend/internal/preview/config/types.go` | `Config`, `Service`, `Prepare`, `Data`, `Postgres`, `Redis`, `MinIO`, `Values`, `PostgresValues`, `RedisValues`, `MinIOValues`, `(*Config).SecretNames` |
| `backend/internal/preview/runtime/runtime.go` | `Spec.PreparedURL`, `Spec.Jobs`, `Service.NoCode`, `Job`, `JobStatus`, `Status.Jobs` |
| `backend/internal/preview/data/data.go` | names, `Shared`, `PrepareKey`, `TemplateKey`, `Template.Stale`, the `Postgres` and `MinIO` interfaces |
| `backend/internal/preview/runtime/kubernetes/kubernetes.go` | `Settings.ToolImage`, `Settings.DataNamespace` (fields only; the runtime piece implements them) |

Rules for every piece: production quality (no TODO, stubs or dev bypasses; `ponytail:` comments for deliberate limits); wrapped errors; validation at boundaries; queries scoped to the workspace; [security.md](../../../docs/tasks/security.md) is binding. Pieces do not edit `tasks.md` files; the merge ticks boxes after the checks ran. Cluster tests go behind `//go:build cluster` and must pass `go vet -tags=cluster ./...`.

## 1. Config (`preview/config`)

`Parse` accepts the full format below. Everything else from [config.md](../../../docs/tasks/config.md) that is not here stays an error: `checks`, `types`, a service `image` and `data.postgres.settings`, `data.redis.prefix_env` → `"<key>" is not supported yet`; anything unknown → `unknown key`.

```yaml
version: 1
image: node:22-alpine            # optional; "" in Config = the runner's default image
prepare:                         # optional
  run: [cmd, cmd]                # or one string; 1..20 commands, each ≤ 8192 chars, no NUL
  watch: [backend/go.sum, frontend/bun.lock, some/folder]   # optional, ≤ 50 clean repo paths
  secrets: [KIT_READ_TOKEN]      # optional, ≤ 20, ValidSecretName, unique
services: { ... as in 1a ... }   # a service may not be named "redis" when data.redis is set
data:                            # optional; each key optional
  postgres:
    version: 16                  # required, 13..18
    extensions: [citext, pgcrypto]   # optional, unique, from the allowed list
    migrate: cd backend && go run ./cmd/server migrate   # optional command
    seed: [backend/db/fixtures/dev_seed.sql]   # optional: a command, or 1..50 repo paths ending in .sql
    watch: [backend/db]          # optional, ≤ 50 clean repo paths
  redis: { version: 7 }          # version 6 or 7, default 7; `redis: {}` is valid
  minio: { seed: backend/testdata/files }   # seed optional, a clean repo folder; `minio: {}` is valid
```

- Repo paths (`watch`, seed files, minio seed) use the 1a `dir` rules: clean, relative, no `..`, no `\`, same character set. Folders cover everything under them. The repo root (`.`) is refused: watching it means "the commit" (leave `watch` out instead) and seeding it would upload the whole repo.
- A config whose `SecretNames()` holds more than `MaxSecrets` names is refused, since the runner can ask for at most that many at once.
- Allowed extensions: `btree_gin, btree_gist, citext, cube, fuzzystrmatch, hstore, intarray, isn, lo, ltree, pg_stat_statements, pg_trgm, pgcrypto, seg, tablefunc, tcn, tsm_system_rows, tsm_system_time, unaccent, uuid-ossp`. Others are refused: the runner creates them as a superuser, and some (untrusted languages, `dblink`, `file_fdw`, `postgres_fdw`, `adminpack`) reach outside the database.
- Values, in addition to 1a:

| Reference | Value | Error when |
|---|---|---|
| `${postgres.url}` | `PostgresValues.URL()` | no `data.postgres` |
| `${postgres.host}`, `.port`, `.user`, `.password`, `.database` | fields | no `data.postgres` |
| `${redis.url}` | `RedisValues.URL()` = `redis://redis:6379/0` | no `data.redis` |
| `${redis.host}`, `${redis.port}` | `redis`, `6379` | no `data.redis` |
| `${minio.endpoint}` | `host:port` | no `data.minio` |
| `${minio.url}` | `MinIOValues.URL()` | no `data.minio` |
| `${minio.bucket}`, `.access_key`, `.secret_key` | fields | no `data.minio` |
| `${secrets.NAME}` | `Values.Secrets[NAME]` | `NAME` not `ValidSecretName` (parse); missing from `Values.Secrets` (`Env`) |

  `Parse` reports reference errors with their line, as 1a does. `Env` returns an error naming the service, env and reference when a value is missing (nil data value or absent secret). The error message for an unknown reference lists every allowed form.
- `Config.Env(v)` gives each service only the values its own env names; nothing else is added to any environment.
- `docs/tasks/examples/mindforge.preview.yml` is the MindForge example of config.md, updated to this format (`image` omitted, `data.postgres.watch`, extensions within the list). A test parses it and checks its services, data and secret names.

## 2. Project secrets

**Table** `project_secrets` (migration 011). `value_enc` = base64 of `secrets.Vault.Encrypt(value)`, the vault the tasks service already holds.

**User API** (session + CSRF, under `workspaces.Middleware`, mounted by `tasks.Service.ProjectRoutes` inside `/projects`, so `app.go` does not change). The project is found with `projects.Store.Get(ctx, cur.ID, userID, slug)`; not visible → 404.

| Method, path | Who | Body / answer |
|---|---|---|
| `GET /api/projects/{slug}/secrets` | member who can see the project | `{"items": ProjectSecret[], "next_cursor": ""}`, sorted by name; at most `MaxSecrets`, so one page. Never values. |
| `PUT /api/projects/{slug}/secrets/{name}` | owner/admin (`cur.CanManage()`), else 403 | `{"value":"..."}`, 1..`MaxSecretValue` bytes, valid UTF-8, no NUL → `204`. Unknown JSON fields → 400. Bad name → 422 with field `name`; bad value → 422 with field `value`. A new name when the project has `MaxSecrets` → 409 "A project holds at most 100 secrets." Upsert sets `updated_by`, `updated_at`. |
| `DELETE /api/projects/{slug}/secrets/{name}` | owner/admin | `204`; 404 if absent or the name is not valid (it can never exist) |

```ts
type ProjectSecret = { name: string; updated_at: string; updated_by: { login: string } | null };
```

PUT and DELETE, in one transaction, take the generation lock (`lockGenerations`) and bump `generation` of the project's tasks that are not closed, exactly as Approve does, so a task that failed for a missing secret is tried again and running ones get the new value.

**Runner API** `POST /api/runner/tasks/{id}/secrets` (`SecretsRequest` → `SecretsResponse`), same middleware, auth and error shapes as the other runner routes:

1. The task must be this runner's (else 404), `desired='running'`, not `closed`, with a project (else 409).
2. `config_sha256` must be approved for the task's project (else 409; also 409 "the approved config does not parse" when its body no longer parses). Its body is parsed with `config.Parse`; `names` (1..`MaxSecrets`, each valid, unique; else 400) must all be in `cfg.SecretNames()` (else 400 naming the first that is not).
3. Values are decrypted and returned; absent names go to `missing` (sorted). `values` is `{}`, never null; `missing` is `[]`, never null.
4. Values never go to logs or events.

**Poll answer.** `runnerTasks` also fills `Task.Ref` (`tasks.ref`), `Task.Project` (`tasks.project_id`, `""` when NULL) and `Task.BaseBranch` (`repos.default_branch` of the task's repo, `""` when unknown).

## 3. Runtime (`preview/runtime/kubernetes`)

Implements the 1b fields of `runtime.Spec`, `Service`, `Job` and `Status` (see `runtime.go` for their meaning).

- **Settings** has `ToolImage string` (has `sh`, `tar`, `gzip`, `curl`; the runner passes its default toolchain image) and `DataNamespace string` (`""` = no data rule); the fields are already in `kubernetes.go`. `ToolImage` empty with a Job that has `UploadURL` → `Ensure` error.
- **Network rule.** With `DataNamespace` set, the task's `default` NetworkPolicy also allows egress to pods labelled `app.kubernetes.io/part-of=shiplog-data` in the namespace `kubernetes.io/metadata.name=<DataNamespace>`, TCP 5432 and 9000 only. Everything else in 1a's rule is unchanged.
- **Prepared archive.** With `Spec.PreparedURL`, the `code` init container first downloads it and unpacks `code/` into `/code` and `home/` into `/home/sl`, then unpacks the code archive over it as today.
- **NoCode.** No `code` init container and no code volume; `wait-for-rules` stays; the container runs `Run` with `sh -c` in `/` (`HOME` and `tmp` volumes stay).
- **Jobs.** A `batch/v1` Job per `Spec.Jobs` entry, named `Job.Name`, labelled like services plus `shiplog.dev/job: <name>`, `backoffLimit: 0`, `activeDeadlineSeconds: TimeoutSecs`, `ttlSecondsAfterFinished` unset (the runner deletes them), same pod hardening, init containers (`wait-for-rules`, `code` with the prepared archive unless `UploadURL` is set) and memory share as a service.
  - Without `UploadURL`: the main container runs `Run` in the Job's image. With it: `Run` is an init container in the Job's image and the main container, in `ToolImage`, lists the code archive's files (`curl -fsS <CodeURL> | tar tz`, first path component stripped), packs every other file under `/code` as `code/…` plus all of `/home/sl` as `home/…` into a gzip tar and streams it with `curl -fsS -X POST -T - -H 'Content-Type: application/gzip' <UploadURL>` (chunked; `--data-binary @-` would read the whole archive into memory first, so the runner's upload handler accepts chunked bodies).
  - `SecretEnv` becomes a `v1.Secret` named `<job name>` (labelled), referenced with `secretKeyRef` by the container that runs `Run` only. Since the runner may not get or list Secrets, a Secret left by a failed create is deleted and created again; one whose Job left the Spec before a retry stays until the namespace is deleted (ponytail in `jobs.go`).
  - Every container uses `terminationMessagePolicy: FallbackToLogsOnError`; `JobStatus.Message` is the failed container's termination message (cut to 2000 bytes).
  - `Ensure` creates missing Jobs (create, not apply: Jobs are immutable) and deletes, with background propagation, this task's Jobs and their Secrets that are not in `Spec.Jobs`. `Status.Jobs` reports each existing Job.
  - `Ensure` with `Spec.Services` empty creates no Deployments and prunes existing ones, as 1a does; the runner always passes the services it wants.
- **RBAC** (`deploy/runner/rbac.yaml`): ClusterRole `shiplog-runner-task` adds `batch/jobs` (get, list, create, delete) and `secrets` (create, delete; no get or list). The admission policy needs no change beyond allowing these kinds in `sl-<instance>-` namespaces; check it and `check-policy.sh`.
- **Toolchain image** `deploy/toolchain/Dockerfile`: Debian bookworm slim; Go, Node 22 and Bun copied from pinned official images (multi-stage, versions pinned by tag); Python 3, git, `postgresql-client`, curl, ca-certificates, tar, gzip; user `sl` uid/gid 1000, `HOME=/home/sl`, `GOPATH=/home/sl/go`, `PATH` with `/home/sl/go/bin` and `/home/sl/.bun/bin` before the system paths. Tools live outside `/home/sl`, which is a volume in pods. CI builds it as `ghcr.io/<owner>/shiplog-toolchain:{main,sha-…}` (matrix entry in `.github/workflows/ci.yml`).
- **Cluster tests** (`//go:build cluster`): a Job runs and reports Done; a failing Job reports its output; a Job's Secret is only in the Run container and is gone after the Job is dropped from the Spec; the upload step posts an archive without the code archive's files (test server in the runner's place); NoCode pod starts `redis:7-alpine` under `restricted`; the data egress rule reaches a pod in a fake data namespace on 5432 and not on another port.

## 4. Data (`preview/data`, `deploy/data`)

`Postgres` and `MinIO` (interfaces in `data.go`) get one implementation each:

```go
func NewPostgres(ctx context.Context, adminURL string) (*PG, error)       // pgxpool to the "postgres" database
func NewMinIO(endpoint, accessKey, secretKey string, secure bool) (*S3, error) // minio-go + madmin-go/v3
```

`*PG` also has `Close()`, which the runner calls on shutdown.

**Postgres**, as superuser (all identifiers quoted with `pgx.Identifier`, passwords as literals through `quote_literal`/`format('%L')` server-side, never concatenated):

- `Check`: `rolsuper` of the login, `REVOKE CONNECT ON DATABASE postgres, template1 FROM PUBLIC`, major from `server_version_num / 10000`.
- `BeginTemplate(name)`: `DROP DATABASE IF EXISTS name WITH (FORCE)`; `DROP ROLE IF EXISTS name`; `CREATE ROLE name LOGIN CREATEROLE PASSWORD <32 random bytes hex>` (migrations may make roles); `CREATE DATABASE name ALLOW_CONNECTIONS false` (owner = administrator); `REVOKE CONNECT ON DATABASE name FROM PUBLIC`; `COMMENT ON DATABASE name IS 'shiplog-template building <unix seconds>'`; `GRANT CONNECT, TEMPORARY ON DATABASE name TO name`; `ALTER DATABASE name ALLOW_CONNECTIONS true`; connected to `name`: `CREATE EXTENSION IF NOT EXISTS` each, `REVOKE ALL ON SCHEMA public FROM PUBLIC` (PUBLIC may create there before Postgres 15; no copy carries that), `ALTER SCHEMA public OWNER TO name`. A new database starts with the default ACL (PUBLIC may connect) and `REVOKE` does not end sessions already open, so no database accepts a connection before its `REVOKE`. Returns host/port from the admin URL.
- `FinishTemplate(name)`: `ALTER ROLE name NOLOGIN NOCREATEROLE PASSWORD NULL`; `pg_terminate_backend` of its connections and of every connection to the database `name` (Postgres refuses to copy a database with open connections); `ALTER DATABASE name ALLOW_CONNECTIONS false`; `COMMENT ON DATABASE name IS 'shiplog-template ready <unix seconds>'`.
- `TemplateReady`: the comment starts with `shiplog-template ready`.
- `EnsureTask(instance, task, template, password)` with `n = TaskDatabase(instance, task)`: role `n` exists or `CREATE ROLE n LOGIN PASSWORD … CONNECTION LIMIT 40` (always `ALTER ROLE … PASSWORD` to the given one); database `n` exists or `CREATE DATABASE n TEMPLATE template ALLOW_CONNECTIONS false`; `REVOKE CONNECT ON DATABASE n FROM PUBLIC`; `ALTER DATABASE n ALLOW_CONNECTIONS true` (both repeated on an existing database, so one left closed by an interrupted pass opens); if not yet owned by `n`: connected to `n`, `REASSIGN OWNED BY template TO n; DROP OWNED BY template` (the drop removes grants and default privileges still naming the template login, so the template role can be dropped while copies exist), then `ALTER DATABASE n OWNER TO n`; update the template's comment time. When the database does not exist yet, a missing or unready template is an error, checked before the role is created so a failure leaves nothing; an existing database needs no template.
- `HasTask(instance, task)`: database `n` exists.
- `DeleteTask`: `DROP DATABASE IF EXISTS n WITH (FORCE)`; `DROP ROLE IF EXISTS n`.
- `List(instance)`: `pg_database` and `pg_roles` names matching `^sl_<instance>_[0-9a-f]{32}$` (task ids via `TaskIDFromHex`) and `^sl_<instance>_t_[0-9a-f]{20}$` (templates, with `Ready` and `LastUsed` from the comment: the time of `building <ts>` or `ready <ts>`; zero without a comment).
- `DropTemplate`: like `DeleteTask` for the template name.
- DB tests (with `dbtest.EnvURL`, skipped when unset, using a random instance and dropping everything they made): a task login cannot connect to another task's database, nor to `postgres`, nor to a copy right after its `CREATE DATABASE` (closed, PUBLIC without CONNECT); PUBLIC cannot create in a copy's `public` schema; it owns and can change its copied tables; the template database stays owned by the administrator after `REASSIGN OWNED` (the trap of design §9.1); every method repeats safely; `List` sees what exists and `DeleteTask` leaves nothing.

**MinIO**: bucket `TaskBucket`, canned policy named like the bucket allowing `s3:*` on `arn:aws:s3:::<bucket>` and `arn:aws:s3:::<bucket>/*` only, user `TaskAccessKey` (20 characters) with secret `TaskSecretKey` (40 characters; MinIO refuses longer) and that policy. `EnsureTask` reports `seeded` when the bucket carries the tag `shiplog-seeded=true`, which `MarkSeeded(bucket)` sets (a bucket tag, not an object the app would list). `DeleteTask` removes all objects (and versions), the bucket, the user and the policy. Unit-test the policy document; cluster-test the rest (`//go:build cluster`, against the `deploy/data` MinIO when `SHIPLOG_TEST_MINIO_URL` and its keys are set), creating the login with a real `TaskSecretKey(Derive(key,"minio"))`.

**Install** `deploy/data/` (kustomize; `kubectl apply -k deploy/data`):

- Namespace `shiplog-data`, Pod Security `restricted`.
- Postgres 16 StatefulSet `postgres`, Service `postgres:5432`, PVC 20 Gi, `-c shared_preload_libraries=pg_stat_statements -c max_connections=400`, superuser password from Secret `shiplog-data-postgres` (key `POSTGRES_PASSWORD`, made by the admin, never in the repo).
- MinIO StatefulSet `minio` (image pinned by release tag), Service `minio:9000`, PVC 20 Gi, root login from Secret `shiplog-data-minio` (`MINIO_ROOT_USER`, `MINIO_ROOT_PASSWORD`).
- Every pod labelled `app.kubernetes.io/part-of: shiplog-data`, hardened like task pods (non-root, no capabilities, seccomp, no token).
- NetworkPolicy: ingress to 5432 and 9000 only from namespace `shiplog-runner` and namespaces labelled `app.kubernetes.io/managed-by=shiplog-runner`.
- `deploy/data/README.md`: install steps, the Secrets to create, and the runner's Secret `shiplog-runner-data` (below).

## 5. Runner (`preview/runner`, `cmd/shiplog-runner`)

**New settings** (fail at start when bad, as 1a):

| Variable | Meaning |
|---|---|
| `SHIPLOG_DEFAULT_IMAGE` | default `ghcr.io/nayanjaiswal1/shiplog-toolchain:main`; used when `image` is absent, and as the runtime's `ToolImage` |
| `SHIPLOG_POSTGRES_ADMIN_URL` | optional; superuser URL of the shared Postgres, from Secret `shiplog-runner-data` |
| `SHIPLOG_MINIO_URL` | optional; `http(s)://host:port` of the shared MinIO, as task pods reach it |
| `SHIPLOG_MINIO_ACCESS_KEY`, `SHIPLOG_MINIO_SECRET_KEY` | required with `SHIPLOG_MINIO_URL`, from `shiplog-runner-data` |
| `SHIPLOG_DATA_NAMESPACE` | default `shiplog-data`; `""` turns the data egress rule off |
| `SHIPLOG_CODE_CACHE_MIB` | default becomes 6144; prepared archives count toward it |

At start, after the isolation check, `Postgres.Check` and `MinIO.Check` run when configured; a failure is reported like a failed isolation check (no tasks taken, retried with the same backoff). A config that asks for a service the runner has no server for fails the task: "this runner has no shared Postgres; set SHIPLOG_POSTGRES_ADMIN_URL". `data.postgres.version` other than the server's major fails the task, naming both.

**Code server additions** (same listener, same 404 rules, constant-time compare):

- `GET /prepared/<task id>/<Derive(key,"prepared")>` serves the prepared archive assigned to the task.
- Prepared archives live at `<data>/prepared/<key>.tar.gz` when shared (the task's ref is its base branch) and at `<data>/prepared/<task id>/<key>.tar.gz` otherwise; the second folder is removed with the task.
- `POST /prepared/<task id>/<Derive(key,"prepare-upload")>` is accepted only while that task's prepare Job runs; body ≤ `MaxPrepared = 2 GiB`; written to the archive's path plus `.part` and renamed when complete and checked. The check reads the decompressed tar stream in one pass: gzip tar, no absolute paths or `..`, top folders `code/` and `home/` only, and no `prepare.secrets` value (raw bytes, across chunk boundaries) in any header name or file content. Compressed bytes are never searched: a secret inside the gzip is invisible there. A file that is itself compressed (`.gz` inside the tar) is not opened (ponytail: one level only; a nested archive or another encoding such as base64 still gets through, as security.md says for logs). A match deletes the file and fails the task with "prepare left the secret NAME in its result; read it from the environment instead of writing it to a file".

**Reconcile (desired running), after the approval step of 1a:**

1. `names := cfg.SecretNames()`; if any, `POST secrets`. Missing ones → `failed` "missing project secrets: A, B. Add them on the project's Secrets page." (a secret change bumps the generation, which retries).
2. Image = `cfg.Image` or `SHIPLOG_DEFAULT_IMAGE`. Report `starting` with detail naming the step ("Installing packages", "Making the database template", "Creating data").
   **Shared or not** (security.md, "Poisoned cache"): `shared = data.Shared(task.Ref, task.BaseBranch)`. Only a shared task's prepare gets `prepare.secrets`, and only shared results are reused by other tasks. Any other ref (a feature branch, a tag, an unknown base branch) runs prepare without those secrets (an event says so: "prepare.secrets are given only to previews of <base branch>") and keys its archive and template with its own task id, so what its code writes reaches no other task.
3. **Prepare** (when `cfg.Prepare`): `key = PrepareKey{project, repo, ref, task id if not shared, image, run, secrets if shared, commit if no watch, watched}` where `watched` hashes each archive file under `Prepare.Watch`. If the archive (path above) exists, use it. Otherwise one task per key builds it (an in-memory key lock; others wait with detail "Waiting for another preview to install packages"): `Ensure` with Job `prepare-<key[:12]>` (Run = the commands joined as `set -e` lines, SecretEnv = the prepare secrets when shared, UploadURL as above, memory = the task's limit minus 256 MiB minus the services the task already runs, timeout 30 min) plus those services: the ones of the task's last successful `Ensure`, none on a fresh task (a service started before its generation's archive is assigned would find no `/prepared` archive and crash-loop). When less than 512 MiB would be left, the services are stopped while the Job runs and return with the final `Ensure` (ponytail in `steps.go`). Done and archive received → drop the Job from the Spec. Failed → drop the Job (and its Secret) from the Spec and `Ensure` without it, then `failed` with the redacted message; the next generation (a secret change, approval, restart) then creates a new Job instead of finding the failed one. Shared archives unused for 7 days are deleted, except those assigned to a task (a pod restart fetches them again); assigning one marks it used (ponytail: rebuilt after a runner restart, since the cache is not persistent).
4. **Postgres** (when `data.postgres`): `tkey = TemplateKey{project, repo, ref, task id if not shared, prepare key, postgres, commit if no watch, watched}`, `tpl = TemplateName(instance, tkey)`. `HasTask` (shared or not) → skip to `EnsureTask`: after a runner restart the task's running services are then known before any Job is applied, so the Job's `Ensure` does not prune them. Not ready → one builder per key (the key lock is held from `BeginTemplate` to `FinishTemplate` or `DropTemplate`): `BeginTemplate`, then Job `pgtpl-<tkey[:12]>` (Run = migrate, then the seed command or `psql -v ON_ERROR_STOP=1 -1 -f <file>` per seed file; Env `PGHOST`, `PGPORT`, `PGUSER`, `PGDATABASE`; SecretEnv `PGPASSWORD`, `DATABASE_URL`; timeout 20 min), then `FinishTemplate`. Failure → drop the Job (and its Secret) from the Spec and `Ensure` without it, `DropTemplate`, task `failed`. Then `EnsureTask(instance, task, tpl, Derive(key,"postgres"))`; a template that is not shared is dropped right after (it holds only that task's copy).
5. **MinIO** (when `data.minio`): `EnsureTask(instance, task, TaskSecretKey(Derive(key,"minio")))`; unless `seeded`, every regular file under `seed` (when set) in the archive is `Put` (≤ 1000 files, ≤ 200 MiB in all, checked before the bucket is made; above → `failed`), then `MarkSeeded`. A pass that fails or a runner restart before the mark copies again (Put overwrites); a marked bucket is never seeded again, in any generation.
6. **Redis** (when `data.redis`): service `redis`, image `redis:<version>-alpine`, `NoCode`, port 6379, Run `redis-server --save '' --appendonly no --maxmemory 64mb --maxmemory-policy allkeys-lru --protected-mode no`, 128 MiB, TCP readiness, counted in the task's memory; not public.
7. Fill `config.Values` and `Ensure` the full Spec (`PreparedURL` = the task's `/prepared/…` URL when there is a prepare) as 1a.

Every message reported to the API (detail and events) first replaces each known secret value of the task (project secrets, database and MinIO passwords) with `[secret NAME]`.

**Delete:** close the route → `rt.Delete(ns)` → `Postgres.DeleteTask` and `MinIO.DeleteTask` (when configured; repeated until they succeed, the fifth failure in a row shown in the detail with the names left) → namespace gone → code cache file and `<data>/prepared/<task id>/` removed → `closed`.

**Repair** (every 5 minutes): also `Postgres.List` and `MinIO.List`. Task ids (or access keys) not in the latest poll answer are reported under `unknown_data` on `/readyz` (`"database …"`, `"bucket …"`, `"MinIO login …"`), never deleted. `/readyz` also gains `data_servers` (`ok`, `failed: …`, `not configured`, `not checked yet`); it is not named `data` because kit's error envelope uses that key. Templates whose build this runner holds the key lock for are skipped; of the rest, those with `Template.Stale(now)` are dropped (a ready one unused for `TemplateMaxIdle`, an unfinished one older than `TemplateBuildMaxAge` = 1 hour, above the 20-minute Job timeout). They hold no task's data.

**Runner unit tests** (fake runtime, Postgres and MinIO) include: poisoned cache (a task on a feature branch gets no prepare secrets, and a second task on that branch builds its own archive and template instead of reusing the first's); a failed prepare or template Job is dropped, and the next generation creates a new Job; repair does not drop a template while its build runs; an upload with a secret inside its gzip-compressed tar is refused; a prepare without `watch` is rebuilt for a new commit.

**Install:** `deploy/runner/runner.yaml` passes the new settings (optional `secretRef` to `shiplog-runner-data`, `optional: true`), the data volume grows to 8 Gi; `deploy/runner/README.md` explains the data servers and the default image.

## 6. Dashboard (`frontend/`)

- `/projects/[slug]`: a **Start preview** button in the header opens the existing dialog with the project fixed (`StartPreview` takes an optional `project` prop that skips the project select). Disabled with a hint when the workspace has no runner (link to `/settings/runners`).
- `/projects/[slug]/secrets` (linked from the project page as **Secrets**): table of names with "updated <time> by <login>". Owners and admins: **Add secret** (name, value as a password field, with a note that the value cannot be read back), **Replace** per row (same form, name fixed), **Delete** with confirmation. Members: the list only, and a note that admins manage secrets. Empty state explains what secrets are for and shows `${secrets.NAME}`. Loading, empty and error states, 375 px, light and dark.
- `lib/types.ts` gains `ProjectSecret`. Server actions in `app/(app)/projects/[slug]/secrets/actions.ts` validate the slug and name before calling the API. kit 0.4 `apiAction` has no PUT, so `actions.ts` holds a small `apiPut` with the same headers and error handling (ponytail: delete it once kit takes PUT). The name rule and value limit are copied from `runnerapi` into `secrets/names.ts`.
- On `/tasks/[id]`, a `failed` detail that names missing secrets links to the project's Secrets page. The page reads the names from the runner's text in §5 step 1 ("missing project secrets: A, B."); a change to that wording must change `missingSecretNames` too.

## 7. Open after 1b

Shared Redis with `prefix_env`; `runtime.LabelJob` if the runner ever needs the Job label (today it is the unexported `labelJob` in the kubernetes package); Postgres `settings`; MinIO public links; a persistent prepared cache; per-service Kubernetes Secrets instead of env values in the Deployment spec (values are readable only by the runner's role today); running MindForge on a real cluster (run-project-preview tasks 0.3 and 5.x).
