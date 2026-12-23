# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Cluster checks cannot run on the build machine; they stay open until CI or the owner runs them.

## 0. Contract
- [x] 0.1 Migration `013_tasks_m3.sql` (applied by the tasks DB tests)
- [x] 0.2 Shared types: runnerapi M3 types and added fields, `config.Types`, `Values.ServiceURLs`, `Service.Refs`
- [x] 0.3 `preview/plan`: merge, split, data rules, with unit tests
- [x] 0.4 `go build ./...`, `go vet ./...` and `go vet -tags=cluster ./...` pass

## 1. API (`internal/tasks`)
- [ ] 1.1 Settings on create (merge, 422, sources), instance options and env
- [ ] 1.2 Shared backend: create, reuse, retire, release on delete and grow; delete refused while in use
- [ ] 1.3 Limits: table routes, queue limit on create, usage
- [ ] 1.4 Fair claim with runner, workspace and person limits; backend claimed with its UI task
- [ ] 1.5 Runner routes: resources, grow; poll servers and leftovers; report choices and disk
- [ ] 1.6 Reads: list filters, summary and detail fields, runners fields, resolve with `github.FileAt`
- [ ] 1.7 DB tests of contracts §8

## 2. Runner
- [ ] 2.1 Plan per generation, choices report, settings memory, disk and env
- [ ] 2.2 Postgres and MinIO containers through the existing data steps; `Postgres.Extensions`; servers report
- [ ] 2.3 Shared backend task and UI-only tasks; backend route on the code port
- [ ] 2.4 Grow detection and pause
- [ ] 2.5 Cleanup ledger: local file, record before create, flusher
- [ ] 2.6 Repair leftovers in every poll; disk checks
- [ ] 2.7 Env, manifests and README
- [ ] 2.8 Unit tests of contracts §8
- [ ] 2.9 Cluster tests for data containers (CI; needs cluster; `go vet -tags=cluster` passes)

## 3. Dashboard
- [ ] 3.1 Task list filters, type labels, memory line, leftovers banner
- [ ] 3.2 Start preview settings and "What will be created" from resolve
- [ ] 3.3 Task details: settings, choices, ledger, backend links
- [ ] 3.4 Settings → Runners memory, servers, leftovers; Settings → Task limits
- [ ] 3.5 375 px, light and dark, loading, empty and error states (needs a browser check)

## 4. On a real cluster (owner; needs cluster)
- [ ] 4.1 Three tasks cannot read each other's data (shared Postgres, shared MinIO, containers)
- [ ] 4.2 Killing the runner at every step of create and delete still ends clean or lists the leftover
- [ ] 4.3 A UI-only task that edits backend code gets its own backend first; the shared backend never runs it
- [ ] 4.4 Fair turns: two people, one with many queued tasks, both get a task started
