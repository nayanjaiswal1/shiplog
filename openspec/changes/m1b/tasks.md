# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Cluster checks cannot run on the build machine; they stay open until CI or the owner runs them.

## 0. Contract
- [x] 0.1 Migration `011_project_secrets.sql` (applied by the tasks DB tests)
- [x] 0.2 Shared types: runnerapi secrets route and task fields (with `base_branch`), config types, runtime jobs, data names, keys and interfaces
- [x] 0.4 Review fixes in the contract and `data.go`: shared results only on the base branch, failed Jobs dropped before retry, unfinished templates kept while built (`Template.Stale`), prepare key carries the commit without `watch`, MinIO secret cut to 40 characters, upload scan over the decompressed tar (unit tests in `data_test.go`)
- [x] 0.3 `go build ./...` and `go vet ./...` pass

## 1. Config
- [ ] 1.1 `image` optional; `prepare` and `data` parsed with line numbers in errors
- [ ] 1.2 `${postgres.*}`, `${redis.*}`, `${minio.*}`, `${secrets.*}` filled in; missing ones reported
- [ ] 1.3 Extension allow-list; repo paths refused outside the repo
- [ ] 1.4 `docs/tasks/examples/mindforge.preview.yml` parses in a test

## 2. Secrets and API
- [ ] 2.1 `GET/PUT/DELETE /api/projects/{slug}/secrets`, write-only, encrypted, generation bump
- [ ] 2.2 `POST /api/runner/tasks/{id}/secrets` returns only approved, named secrets
- [ ] 2.3 Poll answer carries `ref`, `project` and `base_branch`
- [ ] 2.4 DB tests: roles, approval, names outside the config, other workspace

## 3. Runtime
- [ ] 3.1 Jobs with Secrets, upload step, termination messages
- [ ] 3.2 Prepared archive unpacked into pods; `NoCode` services
- [ ] 3.3 Egress to the data namespace on 5432 and 9000 only
- [ ] 3.4 RBAC for jobs and secrets; admission policy checked
- [ ] 3.5 Toolchain Dockerfile and CI image build
- [ ] 3.6 Cluster tests (CI; needs cluster)

## 4. Data
- [ ] 4.1 Postgres template, task copy, REVOKE, extensions, delete
- [ ] 4.2 DB test: one task cannot open another's database; its own tables are its own; delete leaves nothing
- [ ] 4.3 MinIO bucket, policy and login; delete
- [ ] 4.4 `deploy/data` manifests and README
- [ ] 4.5 MinIO cluster test with a real 40-character secret (CI; needs cluster)

## 5. Runner
- [ ] 5.1 Settings, data checks at start
- [ ] 5.2 Secrets fetch, prepare Job and upload with secret scan, template Job, task data, Redis
- [ ] 5.3 Delete order and repair listing of data leftovers
- [ ] 5.4 Redaction of known values in reports
- [ ] 5.5 Unit tests with fake runtime, Postgres and MinIO, including the review cases in contracts §5 (poisoned cache, failed Job retried, template kept while built, secret inside the gzip refused, new commit without `watch`)

## 6. Dashboard
- [ ] 6.1 Start preview on project pages
- [ ] 6.2 Project Secrets page
- [ ] 6.3 375 px, light and dark, loading, empty and error states

## 7. On a real cluster (owner; needs cluster)
- [ ] 7.1 Install `deploy/data` and the runner with data settings
- [ ] 7.2 MindForge starts from the example; sign in works
- [ ] 7.3 Two at once; delete one; nothing of it left in Postgres, MinIO or the cluster
