# Milestone 6: fast start, sleep, Codex

Status: draft, built against [contracts.md](contracts.md). Milestone 6 of the [roadmap](../../../docs/tasks/roadmap.md#6-fast-start-and-codex), on top of milestones 1 to [5](../m5/contracts.md).

## Why

A task starts from nothing today: a new namespace, a code download from GitHub, packages unpacked, images pulled. A preview then runs until it is deleted, holding memory nobody uses. And only Claude Code can do the work. Milestone 6 makes starts fast (design §7.5), lets idle previews sleep and wake on a visit (design §7.6), and adds Codex as a second agent that a task can switch to without losing its code or history (design §10, spec §15 items 6 and the speed goals).

## What changes

- **Codex.** A `coding.Agent` for `codex exec --json` with `resume`, passing the same contract test as Claude, behind the same model gateway (a pass per turn, the OpenAI key only in the runner's memory). Keys for OpenAI in Settings → Coding agents.
- **Switching agent.** From the next message; the new agent starts a fresh session with a handover of what happened so far. The chat shows where the switch happened.
- **Sleep and wake.** After the task's idle time with no visit and no work, its services scale to zero; live-reload connections do not count as visits. Opening the link shows a "Waking up" page and starts them again. After 14 days asleep the owner is asked whether to delete it.
- **Project images.** The kept result of `prepare` is reused by tasks of the base branch, rebuilt when watched files change or in the background after 7 days, the old one used until the new one works.
- **Bare repo cache.** One bare repo per project on the runner, fetched with a short read-only token; a task only fetches what is new. GitHub's archive stays the fallback.
- **Waiting workspaces.** One ready namespace per recently used project, code and packages in place and the agent pod started, holding no secrets until a task takes it.
- **Template database copies** stay as built in milestones 1b and 3.

## Not included

See [contracts.md §10](contracts.md#10-not-in-milestone-6).

## Effect on shiplog

One migration (`016_tasks_m6.sql`). Runner protocol: new fields and one new path only (major stays 1). New env vars: API `SHIPLOG_TASK_IDLE_MINUTES`; runner `SHIPLOG_POOL_SIZE`, `SHIPLOG_POOL_MAX`, `SHIPLOG_IMAGE_MAX_AGE`, `SHIPLOG_REPO_CACHE_MIB`. The runner image gains `git`; the agent image gains the Codex CLI. New package `internal/coding/codex`.

## Needs

- An OpenAI API key and a cluster to record real Codex output and to measure the speed goals (spec §15); owner or CI.
- The owner decides the open items in the roadmap's milestone 6 status.
