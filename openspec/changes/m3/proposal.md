# Milestone 3: many tasks and data choices

Status: draft, built against [contracts.md](contracts.md). Milestone 3 of the [roadmap](../../../docs/tasks/roadmap.md), on top of milestones 1 ([1a](../run-project-preview/contracts.md), [1b](../m1b/contracts.md)) and [2](../m2/contracts.md).

## Why

One preview at a time proves the idea; real use is several tasks at once, by several people, on one small machine. That needs fixed rules for which data a task shares, UI-only tasks that do not each start a backend, limits and fair turns so one person cannot fill the runner, and cleanup that never leaves things behind without saying so.

## What changes

- **Settings and plan.** A pure `preview/plan` package merges settings (built-in, then layers; env by name, limits cut to the instance ceiling) and decides shared-or-new data per service with a reason (spec §9). The API stores the final settings and their sources on the task; `POST /api/tasks/resolve` shows them before start; the runner applies the same rules to the config it finds.
- **Data containers.** Postgres and MinIO run as a container in the task's namespace when the shared server cannot serve the config (other major, missing extension, none configured) or when the user asks. Redis stays a container per task.
- **UI-only tasks and the shared backend** (design §7.7). `types.ui` in `preview.yml`; a UI-only task runs only its UI services and reaches a per-project shared backend (a hidden-kind task on the base branch) through the runner. When the agent changes a file outside `types.ui`, the task becomes full stack before that code runs anywhere: its own data and backend start, then the frontend is pointed at them.
- **Cleanup ledger and repair loop** (design §13). Each namespace, database, bucket and login is recorded (locally, then with the API) before it is made and as it is deleted, with failed attempts and the last error; the dashboard shows stuck ones by exact name and the runner's leftovers (marked things with no record), which are never deleted.
- **Limits and fair turns** (design §16.1). Runner memory and per-task memory, workspace and person limits (running tasks, memory, queued tasks), chosen in one transaction: least memory in use first, then the person's oldest task.
- **Volume checks.** The runner measures each task's code volume and stops a task that passes its disk setting.
- **Task list filters**: project, state, type, agent.

## Not included

Templates and project defaults (milestone 4: the merge takes their layers already), rules, a shared Redis (`prefix_env`), backend-only tasks, moving tasks between runners, sleep and wake, asking before a UI-only task grows when memory is short (it fails with the reason instead).

## Effect on shiplog

One migration (`013_tasks_m3.sql`). New user routes `POST /api/tasks/resolve`, `/api/task-limits`; filters on `GET /api/tasks`; more fields on tasks and runners. Two runner routes (`resources`, `grow`) and added fields on poll, task and state report; protocol stays major 1 because both sides ship together and every field is additive. `preview.yml` accepts `types.ui`. The runner's code port also serves the backend route for UI-only tasks.

## Needs

- Nothing new on the cluster: data containers use images the cluster pulls (`postgres:<major>-bookworm`, the pinned MinIO release), the code port is already open from task pods.
- The real-cluster checks of the roadmap (three tasks cannot read each other's data, killing the runner at every step still ends clean, a UI-only task that edits backend code gets its own backend first) need the owner or CI.
