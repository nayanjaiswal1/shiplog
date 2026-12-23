# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Cluster checks cannot run on the build machine; they stay open until CI or the owner runs them.

## 0. Contract
- [x] 0.1 Migration `015_tasks_m5.sql` (applied by the tasks DB tests)
- [x] 0.2 `runnerapi/m5.go` with validators and tests; `Task.Push`, `Task.Fork`
- [x] 0.3 `gitprovider.Provider`, `Factory`, errors; `gitprovidertest.Fake` with a test
- [x] 0.4 Postgres 17 (`postgres:17.7-bookworm`) in `deploy/data`, and the tests and docs that named the shared server's 16
- [x] 0.5 `go build ./...`, `go vet ./...` and `go vet -tags=cluster ./...` pass

## 1. gitprovider (`internal/gitprovider/ghprovider`, `gitprovidertest/run.go`, `internal/github`)
- [ ] 1.1 `github.App.ScopedToken` with its test
- [ ] 1.2 `ghprovider.New`, `NewFactory`: push token, open PR (idempotent), get PR, list open PRs with ETag, upsert comment
- [ ] 1.3 `gitprovidertest.Run`, passing on `Fake` and on `ghprovider` against an httptest GitHub

## 2. API (`internal/tasks`, `internal/ghsync`, `cmd/shiplog`, `internal/config`, `internal/workspaces`)
- [ ] 2.1 Push and PR routes, draft, changes, delete guard, Detail and Summary fields
- [ ] 2.2 Runner routes: push token, push report (opens the PR), work report; poll carries `Push` and `Fork`; claim takes kind `pr` and waits for fork approval; secrets 409 for forks
- [ ] 2.3 Comment job
- [ ] 2.4 Webhook queues `pr-preview-sync`; the sync job; fork approval; PR previews switch
- [ ] 2.5 One-minute check, `SHIPLOG_PR_CHECK_INTERVAL`; wiring of the factory, jobs and check in `cmd/shiplog`
- [ ] 2.6 DB tests of contracts §9

## 3. Runner (`internal/preview/runner`, `internal/preview/runtime`, `cmd/shiplog-runner`, `deploy/runner`, `deploy/agent`)
- [ ] 3.1 Workspace git init, leftover commit and work report after each turn; agent note
- [ ] 3.2 Bundle, bundle route, push token, push Job (`runtime.Job.NoCode`, result from the Job), reports, cleanup, re-run after restart
- [ ] 3.3 Push script tests against local repos (contracts §9)
- [ ] 3.4 KindPR: commit change updates code in place; `Fork` gets no secrets
- [ ] 3.5 Cluster tests compile (`go vet -tags=cluster ./...`)

## 4. Dashboard (`frontend`)
- [x] 4.1 Types and API calls; Create PR dialog; push status line; PR chip; Push changes
- [x] 4.2 Changes tab; delete with unpushed work
- [x] 4.3 Tasks list PR column; PR preview task page with fork approval
- [x] 4.4 Project PR previews switch
- [ ] 4.5 Typecheck, lint, tests (pass: tsc, vp lint, vitest 8 files / 87 tests); 375 px and both themes (browser check open until someone runs it against an API with the m5 routes)

## 5. Deploy and docs (`deploy/data`, `.github`, `docs`, `LICENSE`)
- [ ] 5.1 MinIO pin with its `ponytail:` upgrade note; NetworkPolicy keeps it cluster-internal
- [ ] 5.2 `LICENSE` (Apache-2.0); headers only where the docs require
- [ ] 5.3 Toolchain image name and tags (`:main`, `:sha-<short>`) in CI and docs; `KIT_READ_TOKEN` documented for MindForge
- [ ] 5.4 Docs: App permissions and webhook events, design §11/§12/§14/§15 as built, security §4 rows, roadmap status of milestone 5

## 6. Real checks (owner or CI)
- [ ] 6.1 Open, push, close and fork on a test repo
- [ ] 6.2 A hostile git hook in the workspace cannot get the token
- [ ] 6.3 Nothing is ever force-pushed (a moved branch is rejected)
- [ ] 6.4 A PR made elsewhere gets a preview, a push updates it in place, closing removes it
