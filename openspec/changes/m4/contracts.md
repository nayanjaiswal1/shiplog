# Contracts for milestone 4 (templates, settings, compare, many machines)

Every piece of milestone 4 is built against this file and the earlier contracts ([1a](../run-project-preview/contracts.md), [1b](../m1b/contracts.md), [2](../m2/contracts.md), [3](../m3/contracts.md)), which still hold where this file does not change them. Code that disagrees with this file is wrong; change this file first, in the same PR, and say why.

Already written, tested and committed (read them; do not change their meaning without changing this file):

| File | What |
|---|---|
| `backend/internal/store/migrations/014_tasks_m4.sql` | `task_templates`, `tasks.template_id/template_name`, `runners.workspace_id` nullable, `runners.labels/accepting`, `workspaces.install_runners`; the only schema change of M4 |
| `backend/internal/runnerapi/m3.go` | `Settings.Agent/Model/Rules/PromptBefore/PromptAfter/Labels`, `Settings.Normalize()` |
| `backend/internal/preview/plan/plan.go` (+ test) | `Partial.Agent/Model/Rules/PromptBefore/PromptAfter/Labels`, `Agents`, `ModelRE`, `LabelRE`, `MaxRules`, `MaxRule`, `MaxRulesBytes`, `MaxPromptText`, `MaxLabels`; `Merge` handles them (rules appended with sources `rules.<i>`, labels replaced, sorted and deduplicated) |
| `backend/internal/tasks/tasks.go` | `CreateInput.Template` (field only; the api piece implements it) |
| `backend/internal/mcptools/tools.go`, `backend/cmd/shiplog/app.go` | `mcptools.Tools(ps, rp, ws, notes, ts *tasks.Service)`; `tools.tasks` field; app builds `taskService` once and passes it to both |

Rules for every piece: production quality (no TODO, stubs or dev bypasses; `ponytail:` comments for deliberate limits with ceiling and upgrade path); wrapped errors; validation at boundaries; every query scoped to the workspace; lists keyset-paginated, bounded, `[]` never `null`; [security.md](../../../docs/tasks/security.md) is binding (keys never in task containers, gateway pass per turn, no GitHub token in workspaces, config approval). Pieces do not edit `tasks.md`; the merge ticks boxes after the checks ran. Cluster tests go behind `//go:build cluster` and must pass `go vet -tags=cluster ./...`. Nothing touches a cluster, docker, GitHub or any remote machine. Each piece runs `gofmt -l` (on LF content; the checkout uses CRLF), `go build ./...`, `go vet ./...`, `go vet -tags=cluster ./...` and its tests (DB tests with `TEST_DATABASE_URL=postgres://shiplog:shiplog@127.0.0.1:55432/shiplog?sslmode=disable`) before it reports done; the web piece runs `bun x tsc --noEmit`, `bun x vp lint` and its unit tests.

**Base.** `feat/tasks-m4`, branched from `feat/tasks-m3`.

## 1. Settings (written, `plan` and `runnerapi`)

`runnerapi.Settings` and `plan.Partial` gain:

| Field (JSON) | Partial | Final default | Merge | Check (422 field) |
|---|---|---|---|---|
| `agent` | `*string` | `plan.Agents[0]` (`claude`) | replace | one of `plan.Agents` (`settings.agent`) |
| `model` | `*string` | `""` (the CLI's) | replace | `plan.ModelRE` (`settings.model`) |
| `rules` | `[]string` | `[]` | **append**, each trimmed; source `rules.<index in final>` | each 1..`MaxRule` bytes, UTF-8, no NUL; final ≤ `MaxRules` and ≤ `MaxRulesBytes` (`settings.rules`) |
| `prompt_before`, `prompt_after` | `*string` | `""` | replace, trimmed | ≤ `MaxPromptText` bytes, UTF-8, no NUL (`settings.prompt_before` / `settings.prompt_after`) |
| `labels` | `*[]string` | `[]` | replace (`[]` clears), sorted, deduplicated | each `plan.LabelRE`, ≤ `MaxLabels` (`settings.labels`) |

Sources keys added: `agent`, `model`, `prompt_before`, `prompt_after`, `labels`, `rules.<i>`. Rows stored before M4 lack these fields: every read of `tasks.settings` (API) and every `Task.Settings` (runner) calls `Normalize()` so lists are `[]`.

## 2. Tables (`014_tasks_m4.sql`, written)

- `task_templates`: `settings` is a `plan.Partial` as JSON (the request's object after `ParseLayer`, re-encoded, so unknown fields never get in). `project_id NULL` = workspace template. One default per project (partial unique index); names unique per `(workspace, project)`.
- `tasks.template_id` (NULL for none, a built-in, or a deleted template) and `tasks.template_name` (`""` when none; the built-in's name for a built-in).
- `runners.workspace_id NULL` = install runner. `runners.labels` (≤ 10, each `plan.LabelRE`, sorted; the API checks the format). `runners.accepting` false = claims nothing new.
- `workspaces.install_runners` (default true): install runners may take this workspace's tasks. Only the tasks package reads or writes it.

## 3. Templates (`internal/tasks`, api piece)

### 3.1 Routes (session or MCP token, CSRF)

`Template` JSON:

```json
{"id": "uuid", "name": "UI change", "description": "", "project": {"slug": "mf", "name": "MindForge"} | null,
 "settings": {<plan.Partial; {} when empty>}, "is_default": false, "builtin": false,
 "created_by": {"login": "x"} | null, "created_at": "…", "updated_at": "…", "can_edit": true}
```

- `GET /api/task-templates?project=<slug>&cursor=` → `{"items": [Template], "next_cursor": "", "builtin": [Template]}`. Without `project`: workspace templates and the templates of every project the caller can see (`projects.Visible`). With `project`: workspace templates and that project's (422 `fields.project` when not visible). Keyset `(updated_at, id)` newest first, page 50. `builtin` is the fixed list of §3.3 on every page (`builtin: true`, `project` and `created_by` null, `can_edit` false, times zero).
- `POST /api/task-templates` body `{"name", "description", "project": "" | slug, "settings": Partial, "is_default": bool}` → 201 `Template`. Name trimmed 1..100 and not a built-in's name, case ignored (`fields.name`; so a task's `template_name` with no `template_id` names a built-in or a deleted template unambiguously), description ≤ 500 (`fields.description`), settings `plan.ParseLayer` then `plan.Merge(inst, {SourceTemplate, p})` only as a check (422 `fields.<FieldError.Field>`), project visible (`fields.project`), `is_default` only with a project (`fields.is_default`). Duplicate name → 409 `{code: "template_exists", message: "A template with this name already exists here."}`.
- `PATCH /api/task-templates/{id}` body: any of `name`, `description`, `settings` (replaces the whole layer), `is_default` → 200 `Template`. The project never changes.
- `DELETE /api/task-templates/{id}` → 204. Tasks keep `template_name`; `template_id` becomes NULL.
- Rights: workspace template: create, edit, delete by owners and admins. Project template: create by any member who can see the project; edit and delete by its creator or owners and admins. Setting `is_default` (true or false) by owners and admins only. 403 `ErrForbidden` otherwise; a template the caller cannot see is 404. Making a template the default clears the project's previous default in the same transaction.

### 3.2 Merge on create and resolve

`POST /api/tasks` and `POST /api/tasks/resolve` bodies add `"template": "" | uuid | "builtin:<slug>"` (`CreateInput.Template`). Unknown, invisible, or another project's template → 422 `fields.template = "No such template for this project."`.

Layers, in order: the project's default template (`SourceProject`) when one exists and it is not the chosen one; the chosen template (`SourceTemplate`); the request's `settings` (`SourceTask`). `plan.Merge(s.opts.Instance, layers...)`. A stored template layer that no longer passes `Merge` (an instance ceiling changed, an agent removed) is a 422 with its field, so the user edits the template.

Create also:

- sets `tasks.template_id` (uuid or NULL) and `template_name`;
- with a prompt: the first message body is `prompt_before`, the prompt and `prompt_after`, the non-empty ones joined with `"\n\n"`; more than `coding.MaxPrompt` bytes → 422 `fields.prompt = "Too long together with the template's text before and after it."`. The task's `agent` is `settings.agent` and `agent_model` is the request's top-level `model` when set (milestone 2 behaviour, `chooseKey`), else `settings.model`; the top-level `model` is also the first message's model;
- with `settings.labels` that no runner usable by the workspace (§5.3) has all of → 422 `fields["settings.labels"] = "No runner has all of these labels: <labels>."` (draining runners count; the task then waits).

`ResolveResult` adds `"template": {"id": uuid | "builtin:<slug>", "name"} | null` and `"project_default": {"id", "name"} | null` (`null` also when the default is the chosen template: it applies once, as the template); a label problem is a sentence in `problems`, not an error. `Detail` adds `"template": {"id": "" | uuid | "builtin:<slug>", "name"} | null` (`id` `""` for a deleted template; a built-in's id is found by its reserved name, so Duplicate keeps it).

### 3.3 Built-in templates

Fixed in Go (api piece), ids `builtin:<slug>`:

| Slug | Name | Description | Settings |
|---|---|---|---|
| `ui-change` | UI change | Only the frontend; the backend is shared. | `{"type": "ui", "rules": ["Reuse existing components. Check the change at 375px wide and in dark mode."]}` |
| `bug-fix` | Bug fix | Full stack, test first. | `{"type": "full", "rules": ["Write a failing test first, then fix the cause."]}` |
| `new-feature` | New feature | Full stack, plan first. | `{"type": "full", "rules": ["Propose a short plan and wait for my answer before writing code."]}` |

ponytail: "Backend change" (needs the backend-only type) and "Try two agents" (needs a second agent) come with milestone 6.

## 4. Compare (api piece)

`GET /api/tasks/compare?a=<id>&b=<id>` → `{"a": CompareSide, "b": CompareSide}`. Both must be visible (404 otherwise, as `Get`); `a == b` or not UUIDs → 422 `fields.a`/`fields.b`.

```json
CompareSide = {"task": Detail, "files": [{"path": "web/app.tsx", "changes": 3}], "files_more": false,
               "agent_seconds": 312, "turns": 2}
```

- `files`: `task_agent_events` of kind `file_changed` with a non-empty `body->>'path'`, grouped by path, `changes` = count, ordered by path, at most 500; `files_more` true when there are more.
- `agent_seconds`: sum of `finished_at - started_at` (whole seconds) of the task's messages that have both; `turns`: count of those messages.
- The previews are opened by the page with the existing `POST /api/tasks/{id}/open`.

ponytail: changed files come from the agent's `file_changed` events, not a git diff; a file changed by a shell command is not listed. Upgrade: the runner's changes answer (design §15 `GET /api/tasks/{id}/changes`, milestone 5).

## 5. Many machines (api piece)

### 5.1 Install admins and install runners

- API env `SHIPLOG_INSTALL_ADMINS`: comma-separated numeric GitHub account ids, compared with `users.github_id`; default empty (nobody may make install runners). Not logins: `users.login` is not unique and a login can be renamed and then registered by someone else. `tasks.Options` gains `InstallAdmins []int64`.
- An install runner (`workspace_id NULL`) is created, edited and deleted only by an install admin, from any workspace.
- `authenticate` reads `COALESCE(workspace_id::text, '')`; `caller.WorkspaceID == ""` marks an install runner. Every runner route that today filters on the caller's workspace must instead check `t.runner_id = caller` and use the task's own `workspace_id` (code download, secrets, agent key, messages, usage, resources, grow; shared backends need no route change, they read code as their oldest user through the task's own workspace). A test runs the whole runner flow of two workspaces' tasks on one install runner and shows it cannot touch a task not assigned to it.

### 5.2 Runner routes

`Runner` JSON adds `"shared": bool` (install runner), `"labels": []`, `"accepting": bool`, `"can_edit": bool`. For an install runner seen by someone who is not an install admin, `open_tasks` and `memory_in_use_mib` count only the caller's workspace's tasks and `leftovers` is `[]` (they name other workspaces' tasks).

- `GET /api/runners` → `{"items": [Runner], "next_cursor", "install_admin": bool, "install_runners": bool}`: the workspace's runners and every install runner, keyset `(created_at, id)` newest first. `install_runners` is the workspace's setting.
- `POST /api/runners` body adds `"shared": bool` and `"labels": []`. `shared` needs an install admin (403), otherwise owners and admins as today. 422 `fields.labels` on a bad label.
- `PATCH /api/runners/{id}` body any of `{"name", "labels", "accepting"}` → 200 `Runner`. Workspace runner: owners and admins; install runner: install admins. Labels as on create (sorted, deduplicated). `accepting` false stops new claims at once; the runner keeps its tasks.
- `DELETE /api/runners/{id}`: as today; for an install runner, install admins only and its open tasks of every workspace count.

### 5.3 Usable runners and the claim

A runner is **usable** by a workspace when it is the workspace's own, or an install runner and `workspaces.install_runners` is true. Create's `ErrNoRunner` = no usable runner. Resolve's servers come from the most recently seen usable runner whose labels contain all of `settings.labels`.

`claim` changes (contracts m3 §5.5 otherwise holds):

1. Row update as today, plus nothing new from the runner (labels and accepting are the dashboard's).
2. One global lock `pg_advisory_xact_lock(hashtextextended('shiplog.claim', 0))` replaces the per-workspace lock, so a workspace runner and an install runner cannot pass a limit together. ponytail: one lock for all claims of the install; ceiling is claim throughput across workspaces; upgrade: per-workspace locks taken in id order.
3. With `accepting` false: claim nothing (steps 4 still runs).
4. Candidates: a workspace runner takes its workspace's tasks; an install runner takes tasks of every workspace with `install_runners`. A task fits only when `to_jsonb(runner.labels) @> COALESCE(t.settings->'labels', '[]')`. Order: the task's workspace memory in use, the person's memory in use, `created_at`, `id`. Workspace and person limits are those of the task's workspace. A UI-only task's shared backend comes with it as today; a backend already on another runner keeps the task waiting.
5. Close unclaimed deleted tasks of the candidate workspaces (as today).

### 5.4 Workspace switch

`GET /api/task-limits` adds `"install_runners": bool`. `PUT /api/task-limits/install-runners` body `{"enabled": bool}` → 204, owners and admins (403). Turning it off does not move claimed tasks.

## 6. Runner (`internal/preview/runner`, runner piece)

- **Rules.** `agentNote` appends, when `t.Settings.Rules` is not empty, `"\n\nRules for this task:\n- <rule>\n- <rule>"` before the existing `coding.Cut(…, coding.MaxField)`; the base note comes first so it is never cut. `Task.Settings` is `Normalize()`d when a poll is read.
- Nothing else in the protocol changes; `Major` stays `1`. A runner of M3 ignores the new fields; an API of M3 sends none.
- **Docs** (design §16.2): `deploy/runner/README.md` gets a "Many machines" section: one runner per cluster (Docker later: one per machine); each runner has its own token, `instance`, preview domain (`SHIPLOG_PREVIEW_URL`, e.g. `https://{host}.m2.preview.example.com`) and its own shared data servers; workspace runners vs install runners (made by an install admin, used by workspaces that allow them); labels are set in Settings → Runners and a task's labels pick runners; removing a machine: "Stop new tasks", wait for or delete its tasks, then delete the runner. `docs/tasks/design.md` §16.2 is updated to say what was built (labels, draining, install runners, global claim lock) and what was not (preferring a runner with the project's image, moving tasks).

## 7. MCP (`internal/mcptools`, mcp piece)

Three tools on `tools.tasks`. The workspace and role come from the subject (`users.MCPSubject`, then `workspaces.Service.Get` for the role, building `workspaces.Current`); `RefreshAccess` as the other tools. Arguments are decoded with `DisallowUnknownFields`.

| Tool | Arguments | Result (JSON text) |
|---|---|---|
| `create_task` | `project` (slug, required), `prompt` (required), `repo` (optional when the project has one repo), `ref` (optional: the repo's default branch), `title`, `template` (`""`, uuid or `builtin:<slug>`), `settings` (object, the same `plan.Partial` as the API), `idempotency_key` (≤ 100) | `{"id", "number", "title", "state", "detail", "settings", "sources"}` |
| `task_status` | `task` (uuid, required) | `{"id", "number", "title", "state", "detail", "preview_url", "type", "template", "choices", "messages": [last 5: {"id", "status", "body" (first 500 bytes), "detail"}], "events": [last 10 timeline lines]}` |
| `send_task_message` | `task` (uuid), `body` (required), `model` (optional) | `{"id", "status"}` |

- They call `tasks.Service.Create`, `Get`, `ListMessages`, `SendMessage`; no SQL in `mcptools`.
- Errors become `mcp.Errorf` with the same sentence the HTTP API gives (`ErrNotFound` → `no task <id>`; `queue_full` its message; `*plan.FieldError` → `<field>: <message>`; `ErrNoRunner`, `ErrNoRef`, `ErrRepoNotInProject` their API messages). An unknown error stays an internal error.
- `Instructions` gains one sentence on the task tools: create, then poll `task_status`, then message; a task's preview link needs the dashboard to open.

## 8. Dashboard (`frontend`, web piece)

Follows `docs/design-language.md` and the `ui-design` skill; loading, empty and error states; 375 px; light and dark.

- **Start dialog** (`start-preview.tsx`, `task-settings.tsx`, `settings-form.ts`): a **Template** select above the prompt (the project's templates, workspace templates, built-ins; the project default marked and applied by the server), and in **Settings**: agent (segmented; one option today), model (text, placeholder "Agent's default"), rules (list of text rows, add/remove, shows the template's and project's rules read-only above with their source), text before/after the prompt (read-only from the template, overridable), labels (chips from the usable runners' labels). "What will be created" sends `template` with the debounced resolve and shows each field's source, including `rules.<i>`, the template and project default names. 422 under the matching inputs (`template`, `settings.*`, `prompt`).
- **Duplicate** (task page header, more menu): `/tasks?new=1&from=<id>` opens the dialog filled from the task: project, repo, ref, template (when its id still exists), the settings fields whose source is `task`, and the prompt from its first message with the template's before/after text removed when it is exactly there.
- **Compare** `/tasks/compare?a=&b=` from `GET /api/tasks/compare`: two previews side by side (iframes after `open`), one at a time with a segmented switch below 768 px; below them, changed files of each (files only in one side marked), agent time and turns, and the settings that differ with their sources. A "Compare with…" action on the task page lists other tasks of the same project.
- **Settings → Templates** (`/settings/templates`, nav entry after Tasks): list with a project filter, built-ins read-only with "Copy", create and edit in a dialog using the same settings fields as the Start dialog (a field left empty is "no opinion"), set or clear the project default (managers), delete with confirmation, the `template_exists` error under the name, a note that env values are visible to every member and secrets belong in project secrets.
- **Settings → Runners**: shared label, labels editor, "Stop new tasks" / "Take new tasks" switch, install runners listed with "Shared by the install"; install admins can add a shared runner (create form gets a "Shared by every workspace" checkbox) and edit or delete them; leftovers as today.
- **Settings → Task limits**: the "Use the install's shared runners" switch (managers; read-only for members).
- **Task page Details**: template name, agent, model, rules with sources, labels, and the runner name.
- `frontend/lib/types.ts`: `TaskSettings` gains `agent`, `model`, `rules`, `prompt_before`, `prompt_after`, `labels`; new `TaskSettingsLayer` (the partial), `TaskTemplate`, `TaskTemplatePage` (`items`, `next_cursor`, `builtin`), `TemplateRef`, `CompareSide`, `CompareResult`; `ResolveResult` gains `template`, `project_default`; `TaskDetail` gains `template`; `Runner` gains `shared`, `labels`, `accepting`, `can_edit`; `RunnerPage` gains `install_admin`, `install_runners`; `TaskLimitsView` gains `install_runners`.

## 9. Tests (each piece; only logic that can break)

- API (DB tests): template CRUD rights (workspace vs project, creator vs member vs manager, default by managers only, one default per project, other workspace 404), 409 on a duplicate name, invalid layer 422; merge order project default → chosen → task with sources, default not applied twice, rules appended; built-ins; first message body joined and too-long 422; template id and name stored and kept after delete; compare (files grouped and bounded, seconds, 404 across workspaces); install runner: create rights, list visibility (counts and leftovers hidden), claim across workspaces honours `install_runners`, labels and `accepting`, two concurrent claims (workspace and install runner) never pass a limit; the runner-route audit test of §5.1; label 422 on create; workspace switch rights.
- Runner: the note with and without rules, the base note never cut by long rules.
- MCP: argument decoding (unknown field refused, missing required), error mapping, and one DB test that creates a task through `create_task` with a fake GitHub (as the tasks tests do) and reads it with `task_status`.
- Web: unit tests for the settings form state with a template (layer body built from the form, rules sources, duplicate prefill and the prompt strip).

## 10. Environment (API)

| Name | Default | Meaning |
|---|---|---|
| `SHIPLOG_INSTALL_ADMINS` | `` | Numeric GitHub account ids that may create, edit and delete install runners |

`internal/config` reads it (comma list, trimmed, each a positive integer GitHub account id, else start fails); `cmd/shiplog/app.go` passes it in `tasks.Options.InstallAdmins`.

## 11. Pieces

| Piece | Owns |
|---|---|
| `api` | `backend/internal/tasks/**`, `backend/internal/config/config.go` (+ test), `backend/cmd/shiplog/app.go` |
| `runner` | `backend/internal/preview/runner/**`, `deploy/runner/**`, `docs/tasks/design.md` (§16.2 only) |
| `mcp` | `backend/internal/mcptools/**` |
| `web` | `frontend/app/(app)/tasks/**`, `frontend/app/(app)/settings/templates/**`, `frontend/app/(app)/settings/runners/**`, `frontend/app/(app)/settings/limits/**`, `frontend/app/(app)/projects/[slug]/page.tsx` (only the `StartPreview` use and its `/api/runners` fetch, typed `RunnerPage` so `install_runners` reaches the label list), `frontend/components/nav-links.tsx`, `frontend/lib/types.ts` |

Shared files (the table at the top) belong to nobody: a piece that finds one wrong stops and reports it instead of editing it.
