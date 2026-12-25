# Milestone 8: release readiness (no publishing)

Status: draft, built against [contracts.md](contracts.md). The part of roadmap [§8 Public release](../../../docs/tasks/roadmap.md#8-public-release) that can be done without the owner, on top of milestones 1 to [7](../m7/contracts.md).

## Why

Milestones 1 to 7 built Tasks and the one-command install. The repo is still written for its one maintainer: the README describes the old MVP, there is no way to report a security problem, no contributor guide, no sample project, and some files name the maintainer's own machines, domain and home folder. The [open-source checklist](../../../docs/open-source.md) lists what must change before the repo can go public. This milestone does every item on it that needs no owner decision, so that only those decisions are left.

## What changes

- **Docs for strangers.** A README that explains what shiplog is, installs it with one command and walks to the first task; `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, issue and PR templates; a docs index, a "first task" guide and an "extending" guide (adding a coding agent or a data service, with the contract tests).
- **Sample project.** `examples/notes`, a tiny full-stack app (API, web, Postgres) with its own `.shiplog/preview.yml`, and shiplog's own `.shiplog/preview.yml`; both are checked by `config.Parse` in a Go test.
- **Security pass.** Every row of [security.md §4](../../../docs/tasks/security.md#4-threats-and-answers) is traced to its code and its test; gaps are fixed or tested; `SECURITY.md` says how to report a problem and what containers do not protect against.
- **Public hygiene.** Personal and machine-specific details are removed or made generic (the k3s overlay and its script, the MindForge golden fixture, local paths in agent skills, the maintainer's test machine in docs); a CI job runs a secret scan and a personal-details scan.

## Not included

Publishing anything, making `kit` or images public, adding or changing the licence file, changing GitHub settings, rewriting history. They are the owner's decisions ([contracts.md §9](contracts.md#9-open-owner-decisions)).

## Effect on shiplog

No migration, no new shared Go types, no new env vars, no API or runner protocol change ([contracts.md §2](contracts.md#2-schema-types-api-protocol-env)). New files at the repo root and under `.github`, `docs`, `examples`; security fixes inside existing packages.
