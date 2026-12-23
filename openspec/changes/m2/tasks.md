# Tasks

Built against [contracts.md](contracts.md). A box is ticked only after its check was run and its output seen. Cluster checks cannot run on the build machine; they stay open until CI or the owner runs them.

## 0. Contract
- [x] 0.1 Migration `012_coding_agents.sql` (applied by the tasks DB tests)
- [x] 0.2 Shared types: `coding` interface and events, runnerapi agent routes and types, `Runtime.Exec`, frontend types
- [x] 0.3 Claude adapter with the contract test against a recorded turn; Kubernetes `Exec`
- [x] 0.4 `go build ./...`, `go vet ./...` and `go vet -tags=cluster ./...` pass

## 1. API (`internal/tasks`)
- [x] 1.1 Agent keys: list, add with Check, edit, pause/resume, replace, delete, usage; generation bumps
- [x] 1.2 Messages, stop, key choice, `TaskDetail.agent`, create with a prompt
- [x] 1.3 SSE events stream with `Last-Event-ID`
- [x] 1.4 Runner routes: agent key, message reports, usage; poll answer `agent`
- [x] 1.5 DB tests: roles and scopes, other workspace, personal key of someone else, paused key not handed out, stopped message ignores later status, repeated events ignored, usage upsert

## 2. Runner and gateway
- [x] 2.1 Settings, agent service in the Spec, reserved name
- [x] 2.2 Turns: exec with the pass on stdin, parse, report, resume, timeout
- [x] 2.3 Stop and key removal: revoke first, then kill
- [x] 2.4 Gateway: pass, provider lock, paths, models, limits, streaming usage, revoke cuts in-flight
- [x] 2.5 Redaction of pass and key in events
- [x] 2.6 Agent Dockerfile, CI image build, runner manifests and README
- [x] 2.7 Unit tests of contracts §6
- [x] 2.8 Review fixes with regression tests: secrets redacted before any cut and in their JSON-escaped forms; NUL stripped by the runner and refused by the API (DB test); usage of a deleted key skipped by the API and refused reports dropped by the gateway; a re-run numbers its events after the stored ones; an agent container not ready in 300 s fails the task

## 3. Runtime
- [x] 3.1 Code PVC, lock script, persistent home, quota
- [x] 3.2 Port 0 services; gateway egress rule
- [x] 3.3 RBAC and admission policy for PVCs and exec
- [ ] 3.4 Cluster tests (CI; needs cluster; `go vet -tags=cluster` passes)

## 4. Dashboard
- [x] 4.1 Settings → Coding agents: keys, add, edit, replace, pause, delete, usage
- [x] 4.2 Task chat with live events, prompt box, Stop, needs-you banner
- [x] 4.3 Prompt in Start preview
- [ ] 4.4 375 px, light and dark, loading, empty and error states (needs a browser check; typecheck, lint and unit tests pass)

## 5. On a real cluster (owner; needs cluster and a key)
- [ ] 5.1 Edit visible in the preview without a restart (needs cluster)
- [ ] 5.2 A follow-up message remembers the first (needs cluster)
- [ ] 5.3 No key or token readable inside the agent container (env, files, process list) (needs cluster)
- [ ] 5.4 Stop and Pause cut a running request at once (needs cluster)
- [ ] 5.5 Record the pinned CLI's real output into `coding/claude/testdata`; decide whether one process per message is fast enough (needs cluster)
