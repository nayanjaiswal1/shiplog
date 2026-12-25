# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Cluster checks cannot run on the build machine; they stay open until CI or the owner runs them.

## 0. Contract
- [x] 0.1 Migration `011_project_secrets.sql` (applied by the tasks DB tests)
- [x] 0.2 Shared types: runnerapi secrets route and task fields (with `base_branch`), config types, runtime jobs, data names, keys and interfaces
- [x] 0.4 Review fixes in the contract and `data.go`: shared results only on the base branch, failed Jobs dropped before retry, unfinished templates kept while built (`Template.Stale`), prepare key carries the commit without `watch`, MinIO secret cut to 40 characters, upload scan over the decompressed tar (unit tests in `data_test.go`)
- [x] 0.3 `go build ./...` and `go vet ./...` pass

## 1. Config
- [x] 1.1 `image` optional; `prepare` and `data` parsed with line numbers in errors
- [x] 1.2 `${postgres.*}`, `${redis.*}`, `${minio.*}`, `${secrets.*}` filled in; missing ones reported
- [x] 1.3 Extension allow-list; repo paths refused outside the repo
- [x] 1.4 `docs/tasks/examples/mindforge.preview.yml` parses in a test

## 2. Secrets and API
- [x] 2.1 `GET/PUT/DELETE /api/projects/{slug}/secrets`, write-only, encrypted, generation bump
- [x] 2.2 `POST /api/runner/tasks/{id}/secrets` returns only approved, named secrets
- [x] 2.3 Poll answer carries `ref`, `project` and `base_branch`
- [x] 2.4 DB tests: roles, approval, names outside the config, other workspace

## 3. Runtime
- [x] 3.1 Jobs with Secrets, upload step, termination messages
- [x] 3.2 Prepared archive unpacked into pods; `NoCode` services
- [x] 3.3 Egress to the data namespace on 5432 and 9000 only
- [ ] 3.4 RBAC for jobs and secrets; admission policy checked (written in `rbac.yaml` and `admission.yaml`; `check-policy.sh` needs cluster)
- [ ] 3.5 Toolchain Dockerfile and CI image build (written; the image build runs only in CI on main, not seen yet)
- [ ] 3.6 Cluster tests (CI; needs cluster)

## 4. Data
- [x] 4.1 Postgres template, task copy, REVOKE, extensions, delete
- [x] 4.2 DB test: one task cannot open another's database; its own tables are its own; delete leaves nothing
- [x] 4.6 New databases are created closed (`ALLOW_CONNECTIONS false`) and opened only after `REVOKE`; PUBLIC loses CREATE on `public`; DB test connects as another task right after create and is refused
- [ ] 4.3 MinIO bucket, policy, login, seeded tag; delete (built; policy unit-tested, the rest needs cluster: 4.5)
- [ ] 4.4 `deploy/data` manifests and README (written, YAML parses; install needs cluster: 7.1)
- [ ] 4.5 MinIO cluster test with a real 40-character secret (CI; needs cluster)

## 5. Runner
- [x] 5.1 Settings, data checks at start
- [x] 5.2 Secrets fetch, prepare Job and upload with secret scan, template Job, task data, Redis
- [x] 5.3 Delete order and repair listing of data leftovers
- [x] 5.4 Redaction of known values in reports
- [x] 5.5 Unit tests with fake runtime, Postgres and MinIO, including the review cases in contracts §5 (poisoned cache, failed Job retried, template kept while built, secret inside the gzip refused, new commit without `watch`)
- [x] 5.6 Review fixes with tests: a fresh task starts no service beside its first prepare; repair keeps archives assigned to tasks; the MinIO seed is redone until the bucket is marked seeded; the runner closes the Postgres pool on shutdown

## 6. Dashboard
- [x] 6.1 Start preview on project pages
- [x] 6.2 Project Secrets page
- [ ] 6.3 375 px, light and dark, loading, empty and error states (not yet checked in a browser)

## 7. On a real cluster (owner; needs cluster)
- [ ] 7.1 Install `deploy/data` and the runner with data settings
- [ ] 7.2 MindForge starts from the example; sign in works
- [ ] 7.3 Two at once; delete one; nothing of it left in Postgres, MinIO or the cluster
