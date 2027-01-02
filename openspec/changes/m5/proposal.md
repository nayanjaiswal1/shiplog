# Milestone 5: GitHub PRs with preview links

Status: draft, built against [contracts.md](contracts.md). Milestone 5 of the [roadmap](../../../docs/tasks/roadmap.md), on top of milestones 1 to [4](../m4/contracts.md).

## Why

A task ends in the dashboard today: the agent's work stays in the task's volume and is lost when the task is deleted. Milestone 5 gets the work out safely as a GitHub branch and PR with the preview link, and gives PRs opened elsewhere their own preview (spec §6.3 steps 6 to 8, §6.5; design §11, §12).

## What changes

- **Workspace git.** The agent's `/code` becomes a git repo with a synthetic base commit; the runner commits what is left after each turn and reports the changed files (paths and line counts only).
- **Push without a token near the agent.** A git bundle leaves the agent's container; a clean throwaway Job replays it onto the real base commit and pushes with a short-lived token for that one repo, never forced, checking branch and base.
- **PRs.** The API opens the PR (title and body drafted from the agent's last reply, editable) and keeps one preview comment up to date. Shiplog never merges or approves.
- **PR previews.** Webhooks (`opened`, `synchronize`, `closed`, labels) and a one-minute check create, update in place and delete previews of PRs made elsewhere, when the project turns them on. Fork PRs wait for an admin's approval of each new commit and get no secrets.
- **gitprovider.** A `Provider` interface with the GitHub implementation, an in-memory fake, and one contract test for both.
- **Dashboard.** Create PR dialog, push status, Changes tab, unpushed-work guard on delete, PR column, fork approval, PR previews switch.
- **Owner decisions of 2026-12-23** applied: Postgres 17 for `deploy/data`, MinIO pinned with its upgrade path, toolchain image name and tags, `KIT_READ_TOKEN`, Apache-2.0 `LICENSE`.

## Not included

See [contracts.md §10](contracts.md#10-not-in-milestone-5).

## Effect on shiplog

One migration (`015_tasks_m5.sql`). The GitHub App needs **Contents: write** and **Pull requests: write**; existing installs must approve them, and everything else keeps working until they do. Runner protocol: new paths and fields only (major stays 1). New API env `SHIPLOG_PR_CHECK_INTERVAL`. New package `internal/gitprovider`.

## Needs

- The owner updates the GitHub App's permissions and approves them on the installation; nothing here changes GitHub settings.
- Real checks (open, push, close and fork on a test repo; a hostile git hook cannot get the token) need the owner or CI with a cluster and a test repo.
