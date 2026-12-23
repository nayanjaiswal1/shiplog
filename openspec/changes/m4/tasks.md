# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Cluster checks cannot run on the build machine; they stay open until CI or the owner runs them.

## 0. Contract
- [x] 0.1 Migration `014_tasks_m4.sql` (applied by the tasks DB tests)
- [x] 0.2 Shared types: `runnerapi.Settings` M4 fields and `Normalize`, `plan.Partial` M4 fields, `CreateInput.Template`, `mcptools.Tools` takes the tasks service
- [x] 0.3 `plan.Merge`: agent, model, rules (appended), prompt texts, labels, with unit tests
- [x] 0.4 `go build ./...`, `go vet ./...` and `go vet -tags=cluster ./...` pass

## 1. API (`internal/tasks`)
- [x] 1.1 Templates: routes, rights, default per project, built-ins
- [x] 1.2 Merge layers on create and resolve; template stored on the task; first message with prompt texts; agent and model from settings
- [x] 1.3 Compare
- [x] 1.4 Install admins, install runners, labels, draining; runner routes keyed by the task's workspace
- [x] 1.5 Claim across workspaces with labels, accepting and the global lock; usable runners on create and resolve
- [x] 1.6 Workspace switch for install runners; `SHIPLOG_INSTALL_ADMINS` (numeric GitHub account ids, matched on `users.github_id`)
- [x] 1.7 DB tests of contracts §9

## 2. Runner
- [x] 2.1 Rules in the agent's note; settings normalised
- [x] 2.2 "Many machines" in deploy/runner/README.md and design §16.2
- [x] 2.3 Unit tests of contracts §9

## 3. MCP
- [x] 3.1 `create_task`, `task_status`, `send_task_message` and error mapping
- [x] 3.2 Tests of contracts §9

## 4. Dashboard
- [x] 4.1 Start dialog: template picker and all settings with sources
- [x] 4.2 Duplicate and Compare
- [x] 4.3 Settings → Templates
- [x] 4.4 Settings → Runners (labels, draining, install runners) and Task limits switch
- [x] 4.5 Task details: template, agent, model, rules, labels
- [ ] 4.6 375 px, light and dark, loading, empty and error states (needs a browser check; not done here)

## 5. On a real cluster (owner; needs cluster)
- [ ] 5.1 A second runner takes tasks; a task with labels goes only to a runner that has them (needs cluster)
- [ ] 5.2 A drained runner keeps its tasks and takes no new one (needs cluster)
- [ ] 5.3 Two workspaces on one install runner cannot see each other's tasks, previews, data or keys (needs cluster)
- [ ] 5.4 A task from prompt to delete without a terminal, with a template and rules the agent follows (needs cluster)
