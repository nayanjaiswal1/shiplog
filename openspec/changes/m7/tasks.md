# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Scripts and the k3s install cannot run on the build machine; they stay open until CI or the owner runs them.

## 0. Contract
- [x] 0.1 Migration `017_tasks_m7.sql` (applied by the tasks DB tests)
- [x] 0.2 `runnerapi/m7.go` (`Checks`, `ValidChecks`) with its test; `PollRequest.Checks`
- [x] 0.3 `setup/types.go`, `tasks/m7.go`, `coding/complete.go`; `tasks.Options.GitHubWebURL` wired in `app.go`
- [x] 0.4 `go build ./...`, `go vet ./...` and `go vet -tags=cluster ./...` pass

## 1. API (`internal/setup`, `config`, `cmd/shiplog`, `tasks/runners.go`, `docs/hosting.md`)
- [x] 1.1 `SHIPLOG_SETUP_TOKEN`; GitHub source env / stored / missing; stored App fills the config; App owner as install admin
- [x] 1.2 `GET /api/setup`, manifest, callback with state cookie and conversion; restart in process (serve and worker)
- [x] 1.3 `shiplog local-runner <name>` and `EnsureLocalRunner`
- [x] 1.4 Poll validates and stores `checks`; `Runner.checks`; `GET /api/setup/checks`
- [x] 1.5 Tests of contracts §11 (api); hosting.md: the setup page and `SHIPLOG_SETUP_TOKEN`

## 2. Draft (`tasks/draft*`, `agentkeys.go`, `http.go`, `coding/*/complete.go`, `github/trees.go`, docs)
- [x] 2.1 `Complete` for Claude and Codex
- [x] 2.2 `github.Client.Tree`; file selection; prompt; parse and one retry; store; summary; new-file URL
- [x] 2.3 Usage without a task, day limit, Usage `kind`; rate limit
- [x] 2.4 Routes; tests of contracts §11 (draft); config.md "Draft it for me", security.md: the API uses the key for drafts

## 3. Install (`deploy/local`, `ci.yml`, runner checks, docs)
- [ ] 3.1 `compose.yaml`, runner overlay, `install.sh`, `uninstall.sh`, all shellcheck-clean (written; `bash -n` and YAML parse pass; shellcheck and a real run only in CI)
- [x] 3.2 Runner sends `Checks`; its tests
- [ ] 3.3 CI job `install` (contracts §7.5)
- [x] 3.4 `docs/install.md`, README section, open-source.md, runner README pointer, `.gitignore`

## 4. Web (`frontend`)
- [x] 4.1 `/setup` page and login "Finish setup"; `/setup` public in `proxy.ts`
- [x] 4.2 Getting started page, navigation link, tasks callout
- [x] 4.3 Draft section on the project's Preview page
- [x] 4.4 Runner checks; "Config draft" usage rows; types
- [ ] 4.5 Typecheck, lint, tests; 375 px and both themes (needs a browser: owner). Typecheck, lint and 137 tests pass; `/setup` and `/login` seen in dark mode at desktop width only

## 5. Checks that need CI or the owner
- [ ] 5.1 CI `install` job green: install twice, runner isolation ok in k3s, check-policy, uninstall leaves nothing
- [ ] 5.2 The full journey on Linux and on Docker Desktop for Windows and macOS: setup page, App made, sign in, App installed, key, draft, first preview at `*.preview.localhost`
- [ ] 5.3 Measured: memory of the k3s container and of the whole install, idle and with one preview

## 6. Review fixes
- [x] 6.1 Manifest always sends `hook_attributes` (`active: false` on loopback); contracts §3.2 and the loopback test updated
- [x] 6.2 `ValidCheckResult` refuses a NUL in `detail` (400, not a JSONB 500); case in `TestValidChecks`
- [ ] 6.3 GitHub accepts the loopback manifest with an inactive hook and creates the App (needs github.com: owner)
