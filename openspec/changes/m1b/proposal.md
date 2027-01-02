# Milestone 1b: data and MindForge

Status: draft, built against [contracts.md](contracts.md). Second half of milestone 1 of the [roadmap](../../../docs/tasks/roadmap.md); the first half is [run-project-preview](../run-project-preview/contracts.md) (1a).

## Why

1a runs a project's services from `.shiplog/preview.yml`, but only with a ready-made image and no data. MindForge, the first real project, needs Postgres, Redis and MinIO, private packages at install time, and a toolchain image. Without them milestone 1 cannot prove its main point: a real full-stack app starts from a config file and its delete leaves nothing behind.

## What changes

- **Config.** `image` becomes optional (a default toolchain image is used). `prepare` and `data` (`postgres`, `redis`, `minio`) are accepted. New values `${postgres.*}`, `${redis.*}`, `${minio.*}`, `${secrets.*}`. `checks`, `types`, a service `image`, `data.postgres.settings` and `data.redis.prefix_env` stay "not supported yet".
- **Project secrets.** Write-only, encrypted, per project. Owners and admins set and delete them in the dashboard; members see names only. A runner receives only the secrets the task's approved config names.
- **Prepare.** A Job runs `prepare.run` once per project image (image, commands, watched files, branch), with `prepare.secrets` only there. Its result is kept by the runner and unpacked into every later pod. A result that contains a secret value is refused.
- **Data.** A shared Postgres: a template database per project and migrations, a database and login per task copied from it, `REVOKE CONNECT FROM PUBLIC`, extensions from an allowed list. A shared MinIO: a bucket and a login limited to it per task, seeded from a repo folder. A Redis container per task.
- **Cleanup.** Delete drops the task's database, login, bucket and MinIO login as well as the namespace. The repair loop reports leftovers of this instance; it never deletes them.
- **Install.** `deploy/data/` installs the shared Postgres and MinIO. `deploy/toolchain/Dockerfile` builds the default image (Go, Node, Bun, Python, git, psql, curl).
- **Dashboard.** **Start preview** on each project page, and a **Secrets** page per project.
- **MindForge.** `docs/tasks/examples/mindforge.preview.yml`, checked by the config tests. It has not been run.

## Not included

Shared Redis with a key prefix, a separate Postgres for custom settings, building a project's Dockerfile, sharing data between tasks, public links to MinIO files, an agent. Moving a task between runners.

## Effect on shiplog

One migration (`011_project_secrets.sql`). New API routes under `/api/projects/{slug}/secrets` and one runner route. The runner protocol stays major 1: the changes only add fields and a route, and both sides ship together.

## Needs

- The shared data servers installed once in the cluster (`deploy/data/README.md`), and the runner given their admin logins.
- The toolchain image built and published (CI does it on `main`).
- For MindForge: the `KIT_READ_TOKEN` project secret, until kit is public.
