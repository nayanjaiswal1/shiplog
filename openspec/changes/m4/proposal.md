# Milestone 4: templates, settings, compare, many machines

Status: draft, built against [contracts.md](contracts.md). Milestone 4 of the [roadmap](../../../docs/tasks/roadmap.md), on top of milestones 1 ([1a](../run-project-preview/contracts.md), [1b](../m1b/contracts.md)), [2](../m2/contracts.md) and [3](../m3/contracts.md).

## Why

Milestone 3 lets several tasks run with their own settings, but each person types them again for every task, the agent's model and rules cannot be set before start, two attempts cannot be judged side by side, and every workspace needs its own machine. Milestone 4 completes the dashboard (spec §8, §10.2, §10.4, §10.5) and lets one install share machines (design §16.2).

## What changes

- **Templates** (spec §8). Workspace and project templates with a project default; three built-in templates. Merge order: built-in → project default → chosen template → the task's own changes; rules are added together; limits are cut to the instance ceiling. The task keeps its final settings; editing a template never changes it.
- **All settings before start.** Agent, model, rules, text before and after the prompt, and runner labels join type, data, env, memory and disk. The Start dialog gets a template picker and every setting with its source; "What will be created" shows the template layers too. The runner adds the rules to the agent's system note on every turn.
- **Compare** (spec §6.4, §10.4). Two tasks side by side: previews, changed files, agent time, settings that differ. **Duplicate** opens the Start dialog filled from a task.
- **Many machines** (design §16.2). Runner labels (a task goes only to a runner with all its labels), draining a runner ("Stop new tasks"), and install runners shared by every workspace that allows them, made by install admins (`SHIPLOG_INSTALL_ADMINS`). The fair claim spans workspaces.
- **Limits UI** adds the workspace's "Use the install's shared runners" switch.
- **MCP**: `create_task`, `task_status`, `send_task_message`, with the same settings and templates as the API.

## Not included

Backend-only tasks and the "Backend change" and "Try two agents" built-in templates (no backend-only type, one agent until milestone 6); model effort; checks and "When finished" (milestone 5); changing rules or labels after start; moving a task between runners; preferring a runner that already has the project's image (no project images before milestone 6); CPU, run time and idle limits per task.

## Effect on shiplog

One migration (`014_tasks_m4.sql`): `task_templates`, `tasks.template_id/template_name`, `runners.workspace_id` nullable plus `labels` and `accepting`, `workspaces.install_runners`. New routes `/api/task-templates`, `GET /api/tasks/compare`, `PATCH /api/runners/{id}`, `PUT /api/task-limits/install-runners`; added fields on create, resolve, detail, runners and limits. Runner protocol: only new fields inside `Settings` (major stays 1). New API env `SHIPLOG_INSTALL_ADMINS`. Three MCP tools.

## Needs

- The owner decides who the install admins are, and whether install runners are on by default for every workspace (the migration says yes).
- The real-cluster checks (a second runner takes tasks; labels route a task; a drained runner takes nothing new; two workspaces on one install runner cannot see each other) need the owner or CI.
