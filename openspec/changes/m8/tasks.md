# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Each piece edits only its own section.

## 0. Contract
- [x] 0.1 `proposal.md`, `contracts.md`, this list; no migration, no shared types, no API/protocol/env change (contracts §2)
- [x] 0.2 `go build ./...`, `go vet ./...` and `go vet -tags=cluster ./...` pass on the branch point

## 1. Docs (contracts §7)
- [x] 1.1 `README.md` for strangers; developer setup moved to `CONTRIBUTING.md`
- [x] 1.2 `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, issue forms and `config.yml`, PR template
- [x] 1.3 `docs/README.md`, `docs/first-task.md`, `docs/extending.md`; `docs/install.md` link
- [x] 1.4 `docs/tasks/config.md`: refused keys marked, sample example
- [x] 1.5 `docs/open-source.md` ticked; roadmap "Status of milestone 8"; generic wording in roadmap
- [x] 1.6 Every relative link resolves (contracts §11)

## 2. Sample (contracts §4)
- [x] 2.1 `examples/notes` (API, web, schema, seed, README)
- [x] 2.2 `examples/notes/.shiplog/preview.yml` and shiplog's own `.shiplog/preview.yml`
- [x] 2.3 `examples_test.go` passes; `bun build` of both servers passes (no run against a cluster)

- [x] 2.4 Review fixes: `NEXT_ALLOWED_DEV_ORIGINS: ${preview.url}` cut to its full host name by `frontend/next.config.ts` (`next-config.test.ts`); http `SHIPLOG_PUBLIC_URL` accepted on `*.localhost` (`config.IsLoopbackHost`, `TestPublicURLHostedNeedsHTTPS`); `examples_test.go` expects the full URL
- [ ] 2.5 Shiplog's own preview and the sample run as previews and live-reload (needs cluster)

## 3. Security (contracts §5)
- [x] 3.1 Items 1 to 13 of §5.2 checked; fixes with failing-first tests
- [x] 3.2 security.md §9 evidence table; every named test exists
- [x] 3.3 `SECURITY.md`
- [ ] 3.4 Person review of push, gateway, delete and approval code (owner)
- Open (fixes that need a schema, API or protocol change; contracts §2):
  - none found. Fixes built: k3s `pod-max-pids` (process limit per task pod, `deploy/local/compose.yaml`; README of `deploy/runner` asks other clusters for it); preview frame sandboxed and new-tab links `noopener noreferrer` in `frontend/app/(app)/tasks`. Tests added: `TestCallbackLogsNoSecret`, `TestNoKeyInErrorsOrLogs`, `TestDeploy*` (`cmd/shiplog-runner`), `TestEventStream` other-workspace case, `untrusted.test.ts`.
  - security.md §8 first box stays open: the admission policy, isolation probe, MinIO logins and push Job are proved on a cluster (CI job `cluster`), and "connecting to production" has no test.
  - Not built (owner): runner and agent images use the moving tag `main` by default; pin `SHIPLOG_VERSION` / `newTag` to `sha-<short>` for a release.

## 4. Hygiene (contracts §6)
- [x] 4.1 `deploy/deploy-k3s.sh` with `SHIPLOG_DOMAIN`; `deploy/k8s/k3s` generic, Postgres pinned (also `ci.yml` and `make db`: `postgres:17.7-bookworm`)
- [x] 4.2 `repo-cleanup` skill removed; no home paths in skills
- [x] 4.3 Made-up golden fixture and `TestGoldenChangelog`; `cmd/golden-fixture` removed; classify and manifest tests genericised
- [x] 4.4 Docs wording (hosting, design, spec, run-project-preview)
- [x] 4.5 `NEXT_TELEMETRY_DISABLED=1` in `frontend/Dockerfile` (already set in both stages; nothing to change)
- [x] 4.6 `.gitleaks.toml`, CI job `hygiene`; both scans pass locally on the tree (the personal-details scan still finds `docs/open-source.md` and `docs/tasks/roadmap.md` until the docs piece merges)
- [x] 4.7 Screenshots reviewed; re-shoot list (owner, with made-up data; not deleted):
  - Private repo name, project name and PR titles, all four variants: `compare-features-*`, `compare-gaps-*`, `compare-unclassified-*`, `project-*`, `projects-*`.
  - The maintainer's GitHub name and avatar in the sidebar, desktop light and dark: `import-project-desktop-*`, `new-project-desktop-*`, `mcp-access-desktop-*`, `not-found-desktop-*`.
  - Fine as they are: `login-*` and the mobile variants of `import-project`, `new-project`, `mcp-access`, `not-found`.

## 5. Owner
- [ ] 5.1 The decisions of contracts §9
