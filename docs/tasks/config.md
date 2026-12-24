# Preview config: `.shiplog/preview.yml`

Status: draft. This is the format milestone 1 will build. It lives in the project's repo, so it is versioned with the code. `shiplog.yml` (project import) is a different file and does not change.

## Rules

- Unknown keys, unknown `${...}` names and cycles are errors with a line number.
- Secret values are never written here. The file names them; an admin enters them in shiplog.
- The file and the image it names must be approved before anything runs. A change needs approval again.
- Paths are inside the repo. `..`, absolute paths and links that lead outside are refused.

## Reference

| Key | Required | Meaning |
|---|---|---|
| `version` | yes | `1` |
| `image` | no | Name of an image with the project's tools only. Without it, a default image with Go, Node, Bun and Python is used. Building a Dockerfile from the repo is not supported yet (not in milestone 6). |
| `prepare.run` | no | Install commands. Run once, saved in the project image, which is also rebuilt in the background when it is older than the runner's `SHIPLOG_IMAGE_MAX_AGE` (7 days). |
| `prepare.watch` | no | Files that cause a new project image when they change on the base branch. Without it, every new commit does. |
| `prepare.secrets` | no | Secrets available only during `prepare` |
| `services.<name>.dir` | no | Folder to run in; default is the repo root |
| `services.<name>.run` | yes | Command that keeps running, with live reload |
| `services.<name>.port` | yes | Port inside the container |
| `services.<name>.ready` | no | Path that returns 2xx when ready. Without it, an open port is enough. |
| `services.<name>.ready_timeout` | no | Default `120s` |
| `services.<name>.public` | one service | Gets the preview link |
| `services.<name>.env` | no | Environment values |
| `services.<name>.memory` | no | MiB; default from the instance |
| `services.<name>.image` | no | **Not supported yet.** Planned: an image for this service only. Every service runs in the project image today. |
| `data.postgres` | no | `version` (required), `extensions`, `migrate`, `seed`, `watch` (files whose content keys the database template; without it, every commit gets its own). `settings`: **not supported yet**. |
| `data.redis` | no | `version` (6 or 7, default 7). `prefix_env`: **not supported yet**; each task gets its own small Redis container. |
| `data.minio` | no | `seed` folder |
| `checks` | no | **Not supported yet.** Planned: named commands that run when the agent finishes. |
| `types.ui` | no | Folders or files a UI-only task may change. Globs such as `frontend/**` are **not supported yet**: a path with `*` is refused. |

A key marked **not supported yet** is refused with that message and its line number, never ignored. Planned: `data.postgres.settings` holds custom server settings, and setting any of them means a separate Postgres container.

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

## Draft it for me

On the project's **Preview settings** page, **Draft it for me** writes a first `.shiplog/preview.yml` with one of your model keys (`POST /api/projects/{slug}/preview-config/draft`). Nothing from the repo runs:

1. shiplog reads the repo through GitHub at the branch's head: the list of paths (the first 2000) and, at most two folders deep, these files: `README*`, `package.json`, `go.mod`, `Makefile`, `Procfile`, `Dockerfile*`, compose files, `.env.example`, `.env.sample`, `pyproject.toml`, `requirements*.txt`, `Gemfile`, `Cargo.toml`, `pom.xml`, `build.gradle*`, `.air.toml`, `vite.config.*`, `next.config.*`, `manage.py`, `prisma/schema.prisma`, and an existing `.shiplog/preview.yml`. Each at most 16 KiB, 96 KiB in all. Never `.env` or any other file.
2. It sends them with this page's format, condensed (`backend/internal/tasks/draft_prompt.md`; change both together), to the key's model: the key's first allowed model, else `claude-opus-5-5` for a Claude key. A Codex key without a model list needs a model named.
3. The answer is checked like a committed file. When the check fails, the model gets one more try with the errors; a second failure stores nothing.
4. The draft is kept per project and repo (a new one replaces it). The page shows what will run, the YAML, **Copy**, and **Create the file on GitHub**. Nothing runs until the file is in the repo and an admin approves it.

Each model call counts on the key's day limit and shows as "Config draft" in the key's Usage. A person can draft 10 times an hour. The draft names secrets as `${secrets.*}` and never fills in values; development secrets use `${random.*}`.

The parser refuses `checks`, `services.<name>.image`, `data.postgres.settings` and `data.redis.prefix_env` for now ("not supported yet"), and `types.ui` takes folders or files, not globs. Drafts leave them out. The sample project below uses none of them; the MindForge example shows the planned format.

## Example: sample project

[examples/notes](../../examples/notes/README.md) is a tiny notes app (a Bun API, a Bun web page and
Postgres) with a working [`.shiplog/preview.yml`](../../examples/notes/.shiplog/preview.yml). It
uses only keys the parser accepts today, and needs nothing installed beyond the default image.
Copy the folder into a new repo to try a first preview ([first task](../first-task.md)).

## Example: MindForge

Written from the MindForge repo and its existing `dv` preview setup. **It has not been run**, and it shows the planned format: `checks` and the glob in `types.ui` are refused today.

```yaml
version: 1
# no image: the default one has Go, Bun, Node, git and psql

prepare:
  run:
    - cd backend && go mod download
    - go install github.com/air-verse/air@latest   # pin the version in the real file
    - cd frontend && bun install --frozen-lockfile
  watch: [backend/go.sum, frontend/bun.lock]
  secrets: [KIT_READ_TOKEN]           # kit is private; see "Private packages" below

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
    version: 17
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
| Postgres version | The shared server in `deploy/data` runs 17 (owner decision of 2026-12-23); the `dv` preview uses 17 | Which one production uses |
| `pg_stat_statements` | Can be created on any server | Reading from it needs a server start-up setting; turn that on in the shared server |

### Private packages: `KIT_READ_TOKEN`

kit (`github.com/nayanjaiswal1/kit`) stays private (owner decision of 2026-12-23). MindForge previews read it through the project secret `KIT_READ_TOKEN`:

1. Make a fine-grained GitHub token with an expiry, for the repo `nayanjaiswal1/kit` only, with read-only Contents.
2. An admin adds it on the MindForge project's Secrets page as `KIT_READ_TOKEN`.
3. The config lists it in `prepare.secrets`. `prepare` gets it as the environment variable `KIT_READ_TOKEN`, and its commands point git at it through git's environment, not a file:

```sh
export GOPRIVATE='github.com/nayanjaiswal1/*' GIT_CONFIG_COUNT=2 \
  GIT_CONFIG_KEY_0="url.https://x-access-token:${KIT_READ_TOKEN}@github.com/nayanjaiswal1/.insteadOf" \
  GIT_CONFIG_VALUE_0=https://github.com/nayanjaiswal1/ \
  GIT_CONFIG_KEY_1="url.https://x-access-token:${KIT_READ_TOKEN}@github.com/nayanjaiswal1/.insteadOf" \
  GIT_CONFIG_VALUE_1=ssh://git@github.com/nayanjaiswal1/
```

- Do not use `git config --global`: it writes the token into `~/.gitconfig`, which is part of the prepared result, and the upload check refuses a result that contains a secret.
- Only `prepare` of the base branch gets it. Services, the agent, other branches and image layers never do; they reuse the prepared result.
- PR previews (milestone 5) have their own `prepare` without `prepare.secrets`, so a MindForge PR preview cannot download kit and fails at `prepare`.
- CI reads kit with the `KIT_DEPLOY_KEY` deploy key instead (`.github/workflows/ci.yml`).

## Example: smallest possible

```yaml
version: 1
services:
  web: { run: npm run dev, port: 3000, public: true }
```
