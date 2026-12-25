# Milestone 7: one-command install

Status: draft, built against [contracts.md](contracts.md). Milestone 7 of the [roadmap](../../../docs/tasks/roadmap.md#7-one-command-install), on top of milestones 1 to [6](../m6/contracts.md).

## Why

Shiplog Tasks runs only on a Kubernetes cluster that someone set up by hand, with a GitHub App and an OAuth app created by hand and their secrets pasted into the environment. Most people who want to try it have Docker and no cluster. Milestone 7 proves the idea of roadmap §7: a small k3s inside Docker, so only the Kubernetes runtime is ever built, and one command that brings up everything on one computer. It also removes the hand-made GitHub setup and the hand-written first `preview.yml` (spec §6.1, §6.2).

## What changes

- **One command.** `deploy/local/install.sh` brings up the dashboard, API, worker and Postgres with Docker Compose, plus k3s in a container with the runner installed in it. It generates its secrets once, can be run again safely (also to upgrade), and prints the setup link. `uninstall.sh` stops it, or with `--purge` removes all its data.
- **Setup page.** On first start the API runs in setup mode. The `/setup` page, opened with the one-time setup token, creates the person's own GitHub App through GitHub's app manifest flow; its secrets are stored encrypted in shiplog, and the API restarts itself in process with GitHub sign-in on.
- **Getting started checks.** GitHub App made and installed, a runner online, network blocking works in its cluster, memory enough for a task, an agent key added; each failure says how to fix it. The runner reports its own checks on every poll.
- **Draft it for me.** For a repo without `.shiplog/preview.yml`, shiplog reads the repo's main files through GitHub and asks the person's own Claude or Codex key to write one. Only a draft that passes the config check is shown, in plain words and as YAML, with a link that opens GitHub's new-file page filled in. Nothing runs until the file is in the repo and approved, as before.
- **Docs and CI.** `docs/install.md` (install, first run, upgrade, uninstall, troubleshooting); a CI job runs the install script twice, checks the runner and network blocking inside k3s, and uninstalls.

## Not included

See [contracts.md §10](contracts.md#10-not-in-milestone-7).

## Effect on shiplog

One migration (`017_tasks_m7.sql`): the stored GitHub App, config drafts, usage without a task, runner checks. Runner protocol: one new field (major stays 1). New env var `SHIPLOG_SETUP_TOKEN` and the local install's settings. New package `internal/setup`; new command `shiplog local-runner`; `coding.Completer` for both agents.

## Needs

- CI (a GitHub runner with Docker) to run the install; the owner to try it on Docker Desktop for Windows and macOS.
- The owner decides the open items in [contracts.md §12](contracts.md#12-open-owner-decisions).
