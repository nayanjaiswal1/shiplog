# Preview config: `.shiplog/preview.yml`

Status: draft. This is the format milestone 1 will build. It lives in the project's repo, so it is versioned with the code. `shiplog.yml` (project import) is a different file and does not change.

## Rules

- Unknown keys, unknown `${...}` names and cycles are errors with a line number.
- Secret values are never written here. The file names them; an admin enters them in shiplog.
- The file and the image or Dockerfile it names must be approved before anything runs. A change needs approval again.
- Paths are inside the repo. `..`, absolute paths and links that lead outside are refused.

## Reference

| Key | Required | Meaning |
|---|---|---|
| `version` | yes | `1` |
| `image` | no | Name of an image, or a Dockerfile in the repo, with the project's tools only. Without it, a default image with Go, Node, Bun and Python is used. Dockerfiles work from milestone 6. |
| `prepare.run` | no | Install commands. Run once, saved in the project image. |
| `prepare.watch` | no | Files that cause a new project image when they change |
| `prepare.secrets` | no | Secrets available only during `prepare` |
| `services.<name>.dir` | no | Folder to run in; default is the repo root |
| `services.<name>.run` | yes | Command that keeps running, with live reload |
| `services.<name>.port` | yes | Port inside the container |
| `services.<name>.ready` | no | Path that returns 2xx when ready. Without it, an open port is enough. |
| `services.<name>.ready_timeout` | no | Default `120s` |
| `services.<name>.public` | one service | Gets the preview link |
| `services.<name>.env` | no | Environment values |
| `services.<name>.memory` | no | Default from the instance |
| `data.postgres` | no | `version`, `extensions`, `settings`, `migrate`, `seed` |
| `data.redis` | no | `version`, `prefix_env` |
| `data.minio` | no | `seed` folder |
| `checks` | no | Named commands that run when the agent finishes |
| `types.ui` | no | Files a UI-only task may change |

`data.postgres.settings` holds custom server settings. Setting any of them means a separate Postgres container.

`data.postgres.migrate` is a command. `data.postgres.seed` is a command or a list of `.sql` files. Both run when the template database is made.

## Values

| Name | Is |
|---|---|
| `${postgres.url}`, `.host`, `.port`, `.user`, `.password`, `.database` | the task's database |
| `${redis.url}`, `${redis.prefix}` | the task's Redis |
| `${minio.endpoint}`, `.bucket`, `.access_key`, `.secret_key` | the task's bucket |
| `${services.<name>.url}` | address of another service, inside the network |
| `${preview.url}`, `${preview.host}` | the public link |
| `${secrets.<NAME>}` | a value an admin entered |
| `${random.<name>}` | 64 random hex characters, made for the task and stable until it is deleted |

`${random.*}` means a project does not need development secrets typed in by hand.

## Example: MindForge

Written from the MindForge repo and its existing `dv` preview setup. **It has not been run.**

```yaml
version: 1
# no image: the default one has Go, Bun, Node, git and psql

prepare:
  run:
    - cd backend && go mod download
    - go install github.com/air-verse/air@latest   # pin the version in the real file
    - cd frontend && bun install --frozen-lockfile
  watch: [backend/go.sum, frontend/bun.lock]
  secrets: [KIT_READ_TOKEN]           # private kit packages; not needed once kit is public

services:
  backend:
    dir: backend
    run: air -c .air.toml             # already uses polling, so reload does not depend on file events
    port: 8090
    ready: /ready
    ready_timeout: 180s               # the first Go build is slow
    env:
      ENV: development
      DATABASE_URL: ${postgres.url}
      REDIS_URL: ${redis.url}
      FRONTEND_URL: ${preview.url}
      CORS_EXTRA_ORIGINS: ${preview.url}
      MINIO_ENDPOINT: ${minio.endpoint}
      MINIO_BUCKET: ${minio.bucket}
      MINIO_ACCESS_KEY: ${minio.access_key}
      MINIO_SECRET_KEY: ${minio.secret_key}
      JWT_SECRET: ${random.jwt}
      COOKIE_SECRET: ${random.cookie}
      ENCRYPTION_KEY: ${random.encryption}
      LAB_TOKEN_SECRET: ${random.lab}
      PRESENCE_ID_SECRET: ${random.presence}
      DIGEST_UNSUBSCRIBE_SECRET: ${random.digest}
      LLM_PROVIDER: disabled
  frontend:
    dir: frontend
    run: bun run dev -H 0.0.0.0 -p 3000
    port: 3000
    public: true
    env:
      BACKEND_URL: ${services.backend.url}
      NEXT_ALLOWED_DEV_ORIGINS: ${preview.host}

data:
  postgres:
    version: 16
    extensions: [btree_gist, citext, pg_stat_statements, pg_trgm, pgcrypto]
    migrate: cd backend && go run ./cmd/server migrate
    seed: [backend/db/fixtures/dev_seed.sql]
  redis: { version: 7 }
  minio: {}

checks:
  backend: cd backend && go vet ./... && go test ./...
  frontend: cd frontend && bun run test

types:
  ui: [frontend/**]
```

### What we know, and what to confirm

| Point | Known | To confirm in milestone 1 |
|---|---|---|
| Migrations | The backend applies them on every start, and has a `migrate` command | That `migrate` works with only the database set. The config checks other required values at start. |
| Seed | `dev_seed.sql` makes five users for local development | That it is enough to sign in and click around |
| Courses | Come from a private content repo through `mf publish` | Left out at first; the preview has no course content |
| Secrets | Six values are required at start | Whether `ENCRYPTION_KEY` accepts 64 hex characters |
| MinIO | Endpoint format is not checked yet | Host and port, or a full address; public links to files |
| Piston, lab proxy | Separate services in the current setup | Which pages break without them |
| Postgres version | Compose uses 16; the `dv` preview uses 17 | Which one production uses |
| `pg_stat_statements` | Can be created on any server | Reading from it needs a server start-up setting; turn that on in the shared server |

## Example: smallest possible

```yaml
version: 1
services:
  web: { run: npm run dev, port: 3000, public: true }
```
