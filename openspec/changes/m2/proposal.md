# Milestone 2: Claude in the task

Status: draft, built against [contracts.md](contracts.md). Milestone 2 of the [roadmap](../../../docs/tasks/roadmap.md), on top of milestone 1 ([1a](../run-project-preview/contracts.md), [1b](../m1b/contracts.md)).

## Why

Milestone 1 runs a project's preview from a config file. The product's point is that someone writes a prompt, watches Claude change the code and sees the preview change. That needs the agent container, a safe way to give it model access, and a chat on the task page.

## What changes

- **Coding agent.** `internal/coding` with the `Agent` interface, the Claude Code adapter and a shared contract test. One `claude -p` process per message in an `agent` container of the task's namespace; its stream-json output becomes common events.
- **Model gateway.** Inside the runner. The agent gets a per-turn pass, never the key; the real key is only in the runner's memory. A pass works only for its task, its provider and while its turn runs. Stop, pause and delete cut it at once.
- **Keys.** Workspace and personal Claude API keys, encrypted, write-only, with pause, resume, replace, delete, limits (tokens per task and day, requests a minute, models, projects) and usage.
- **Messages and chat.** A message API with a queue, Stop, a live event stream (SSE), a prompt box and chat on the task page, a prompt in Start preview. The next message continues the CLI session.
- **Runtime.** A shared code volume per task, so the agent's edits reach the dev servers; `exec` into the agent container.

## Not included

Codex, CLI subscription logins, questions from the agent, switching agents, git commits and pushes, PRs, MCP task tools.

## Effect on shiplog

One migration (`012_coding_agents.sql`). New user routes under `/api/agent-keys` and `/api/tasks/{id}/messages|stop|events`; three runner routes. Runner protocol stays major 1 (fields and routes added; both sides ship together). The runner gets `pods/exec` and PVC rights in task namespaces and a new port (8083) reachable from task pods.

## Needs

- The agent image built and published (CI), on top of the toolchain image of 1b.
- A storage class that can bind a ReadWriteOnce volume per task (k3s local-path does).
- A real Claude API key for the by-hand checks; CI uses recorded output only.
