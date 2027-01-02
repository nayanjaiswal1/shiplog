# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Cluster checks cannot run on the build machine; they stay open until CI or the owner runs them.

## 0. Contract
- [x] 0.1 Migration `016_tasks_m6.sql` (applied by the tasks DB tests)
- [x] 0.2 `runnerapi/m6.go` with validators and tests; `Cache`, `Pool`, `Namespace`, `StateAsleep`, `Handover`, `IdleMinutes`
- [x] 0.3 `coding.Upstream` `KeyPrefix`, `Headers`, `BaseURLPath`; contract test updated; `coding/agents` registry used by both binaries
- [x] 0.4 `runtime.Spec.Pool`, `Spec.Asleep`, `Found.Pool`, `LabelPool`, `PoolNamespace` with its test
- [x] 0.5 `go build ./...`, `go vet ./...` and `go vet -tags=cluster ./...` pass

## 1. Agents (`internal/coding/codex`, `internal/coding/gateway`, `coding/agents`, `deploy/agent`, docs)
- [x] 1.1 Codex adapter (`Upstream`, `Check`, `Command`, `Parse`) passing `codingtest.Run` with its recording
- [x] 1.2 Gateway: key prefix, per-upstream headers, Responses usage (every `response.*` end event, usage read from the tail of an oversized line or body, an estimate for a billed answer without one); tests of contracts §11
- [x] 1.3 `agents.All()` adds Codex; agent image pins `@openai/codex@0.147.0`
- [x] 1.4 Docs: design §7.5/§7.6/§10/§13 as built, security §5 for Codex, spec states, roadmap status of milestone 6

## 2. API (`internal/tasks`, `plan`, `gitprovider`, `github`, `mcptools`, `config`, `cmd/shiplog`)
- [x] 2.1 Codex keys (an `sk-ant-` value is refused as Codex before any check is sent); `plan.Agents`; agent filter; needs-you sentence per provider; MCP `agent`
- [x] 2.2 Agent switch with handover; `agent` on messages; poll `Handover`
- [x] 2.3 `idle_minutes` setting and `SHIPLOG_TASK_IDLE_MINUTES`
- [x] 2.4 Asleep state, `asleep_since`, `ask_delete`, `POST …/keep`, no comment on wake
- [x] 2.5 `CloneToken` in gitprovider (GitHub, Fake, contract test) and `PathCloneToken`
- [x] 2.6 Poll `Pool` targets, `Cache` stored, `GET /api/projects/{slug}/preview-cache`, `StateReport.Namespace`, `Task.Namespace`
- [x] 2.7 DB tests of contracts §11

## 3. Cluster (`internal/preview/runtime/kubernetes`, `deploy/runner` policy)
- [x] 3.1 `Spec.Pool` namespaces and taking one for a task (label swap); validator
- [x] 3.2 `Spec.Asleep` scaling; `Status` while asleep; `List` with `Found.Pool`
- [ ] 3.3 Admission policy and `check-policy.sh` allow the label swap; cluster tests compile (`go vet -tags=cluster ./...` passes here; running `check-policy.sh` and the cluster tests needs cluster)

## 4. Runner (`internal/preview/runner`, `proxy`, `data`, `config`, `cmd/shiplog-runner`, `deploy/runner`, `backend/Dockerfile`)
- [x] 4.1 Proxy visits, asleep routes, waking page
- [x] 4.2 Sleep after idle and wake (visit, message, push, backend proxy, a UI-only task waiting for its asleep backend); the route keeps the waking page until ready; restart keeps asleep
- [x] 4.3 Bare repo cache with clone token, fallback to `PathCode`; runner image with git
- [x] 4.4 Project image rebuild by age; `CacheReport.Images`
- [x] 4.5 Waiting workspaces: make, take (namespace reported first; a failed report is retried, never given back to the pool), refresh, memory, repair; `CacheReport.Pool`
- [x] 4.6 Agent env for every agent; session per provider; handover in the note; Codex wired through `agents.All()`
- [x] 4.7 Ready event with the start path and time; env vars documented
- [x] 4.8 Unit tests of contracts §11

## 5. Dashboard (`frontend`)
- [x] 5.1 Types and API calls; agent choice with Codex; Codex keys
- [x] 5.2 Agent switch in the composer; chat divider
- [x] 5.3 Asleep and waking states; 14-day banner with Keep; Sleep after setting
- [x] 5.4 Project → Preview "Fast start" section
- [ ] 5.5 Typecheck, lint, tests (pass here); 375 px and both themes (browser check open until someone runs it)

## 6. Real checks (owner or CI)
- [ ] 6.1 Codex runs a turn and resumes through the gateway; no OpenAI key readable in the agent container (needs a key and a cluster); record its real output into `coding/codex/testdata`
- [ ] 6.2 Switching a task from Claude to Codex keeps the code, the preview and a readable history (spec §15.6) (needs cluster)
- [ ] 6.3 Speed goals of spec §15 measured on MindForge with a waiting workspace and a project image, written into the spec (needs cluster)
- [ ] 6.4 A preview sleeps after its idle time with a live-reload tab open, wakes on a visit within 30 s, and keeps its files and data (needs cluster)
- [ ] 6.5 A waiting workspace holds no secret (inspect its namespace) and is taken by a new task (needs cluster)
