# Open-source checklist

The repo stays private until every "must" is done. Building can continue meanwhile. Milestone 8
(release readiness, [contract](../openspec/changes/m8/contracts.md)) did everything here that needs
no owner decision and publishes nothing; what is left is the owner's.

## Must, before going public

- [ ] **Decide what happens to `kit`.** shiplog and MindForge both depend on it, and it is private, so nobody else can build shiplog. Recommended: **make `kit` public** under the same licence. shiplog uses it throughout the backend and the UI, so copying it in would leave two versions to maintain. For now (owner decision of 2026-12-23) kit stays private: CI reads it with the `KIT_DEPLOY_KEY` deploy key, and MindForge previews with the `KIT_READ_TOKEN` project secret ([config.md](tasks/config.md#private-packages-kit_read_token)). The [README](../README.md) and [CONTRIBUTING.md](../CONTRIBUTING.md) say plainly what this means for strangers. Going public still needs this decided.
- [x] **Remove MindForge data.** Milestone 8 replaced the real fixture with a made-up one (`backend/internal/core/testdata/sample.json`, repo `acme/notes`, test `TestGoldenChangelog`), removed the command that snapshotted the private repo, and made the classify and manifest tests use made-up repos and titles. The old files stay in git history: see "Decide about history". Screenshots were reviewed; those that show private data are listed for a re-shoot with made-up data in the [milestone 8 task list](../openspec/changes/m8/tasks.md) (owner).
- [ ] **Decide about history.** Publishing the current repo publishes all old commits and branches, including the old fixture, the old deploy files and the scan's test keys. Recommended: publish a fresh repo with a clean first commit and keep the old one private.
- [ ] **Secret scan** of exactly what will be published, for shiplog and `kit`. First scan, 2026-12-21, gitleaks over all branches: 6 matches in shiplog and 2 in `kit`, all in `secrets_test.go` (test keys). Milestone 8 added the CI job `hygiene`: gitleaks at a pinned version over the history with [`.gitleaks.toml`](../.gitleaks.toml), which allowlists exactly the paths the scan flags (fake keys in `runnerapi/m6_test.go` and `tasks/m6_test.go`, and the history-only `backend/pkg/secrets/secrets_test.go`), and a scan for personal details. Still to do: confirm those keys were never used anywhere, and scan `kit` the same way.
- [ ] **Licence.** Apache-2.0, decided on 2026-12-23; [`LICENSE`](../LICENSE) holds the full text. No header in each file: the Apache licence does not require one. Still to do: check that dependencies allow it (a licence report can be run on request), and give `kit` a licence if it goes public.
- [ ] **Two ways to install**: Kubernetes files for web, API, runner and Postgres, and one command with Docker Compose for people without a cluster. Done: the one command (`deploy/local/install.sh`, [install.md](install.md)), with the runner in a local k3s and a CI job that installs, re-installs and removes it; the single-machine k3s files (`deploy/k8s/k3s`) now include Postgres, pinned like every other Postgres image, and a domain of your choice. Still open: readable images (see "Public images") or read access to `kit` for `--build`, and a check on Docker Desktop for macOS and Windows.
- [ ] **Sign-in for self-hosters** without the maintainer's GitHub App: a guided way to create their own. Done (milestone 7): the setup page creates the App through GitHub's app manifest flow, and [first-task.md](first-task.md) walks through it. Open until it is proven end to end with a real GitHub account; the App's "Expire user authorization tokens" setting still has to be turned off by hand.
- [ ] **Public images** on GHCR, or build locally by default.
- [x] **`SECURITY.md`**: [how to report a problem](../SECURITY.md), and what container isolation does not protect against. It relies on GitHub's private vulnerability reporting, which the owner turns on when the repo goes public.
- [x] **Generic deployment files.** The single-machine k3s script and manifests name no domain, machine or tunnel (the script requires `SHIPLOG_DOMAIN`), docs say "a test k3s machine", and the machine-specific maintenance skill left the repo. The CI job `hygiene` fails if personal details come back.
- [ ] **CI without private access**, so a contributor's PR can pass. Today only the `hygiene` job runs without `kit`; every other job needs it (see the `kit` decision).
- [ ] **Check provider terms** for running Claude Code and Codex with a user's own login.
- [ ] **Check the name** "shiplog" for conflicts.

## Should

- [x] [`CONTRIBUTING.md`](../CONTRIBUTING.md), [issue forms](../.github/ISSUE_TEMPLATE) with a private security contact, a [pull request template](../.github/pull_request_template.md), the [code of conduct](../CODE_OF_CONDUCT.md) (Contributor Covenant 2.1)
- [x] A small sample project that shows a full-stack preview: [examples/notes](../examples/notes/README.md)
- [x] README: what it is, one picture, install, first task ([README](../README.md), [first-task.md](first-task.md), docs index [docs/README.md](README.md))
- [x] Telemetry: none. shiplog sends nothing home, and the web image sets `NEXT_TELEMETRY_DISABLED=1`.
- [x] How to add a coding agent or data service, with the contract tests: [extending.md](extending.md)

## How a stranger will use it

The goal:

1. Clone the repo and run one command. It needs only Docker. People with a Kubernetes cluster use the install files instead.
2. Open `localhost`. A setup page creates their own GitHub App in a few clicks, using GitHub's app manifest flow, and signs them in.
3. Add their own Claude or Codex key.
4. Pick a repo. The AI drafts `.shiplog/preview.yml`; they approve it.
5. Write the first task and open its preview. A sample project is there to try first.

Their code, keys and data stay on their machine, apart from what goes to GitHub and to the AI provider they chose. They never need the maintainer's server.

Status after milestone 8: every step exists and is written down ([install.md](install.md), [first-task.md](first-task.md), [examples/notes](../examples/notes/README.md)). It does not work for a stranger yet: `kit` is private and the images are not public, so step 1 needs access the maintainer gives. The one command and the guided GitHub setup are not yet proven on Docker Desktop or with a stranger's account.

## Decisions for the owner

The list of [milestone 8, §9](../openspec/changes/m8/contracts.md#9-open-owner-decisions):

1. **Licence:** Apache-2.0, decided on 2026-12-23; `LICENSE` exists. Confirm the dependencies' licences allow it, and give `kit` a licence if it goes public.
2. **`kit` public, or copied into shiplog?** Private for now (2026-12-23), so strangers cannot build, and a contributor's PR fails every CI job except `hygiene`.
3. **Fresh history**, or publish the existing one? The existing history holds the old fixture, the personal deploy files and the scan's test keys. Recommended: a fresh repo with one clean first commit.
4. **Images public** on GHCR (`shiplog-backend`, `-frontend`, `-runner`, `-agent`, `-toolchain`), or build locally by default.
5. **Private vulnerability reporting** turned on when the repo goes public (SECURITY.md relies on it), and a dedicated security and conduct address if wanted.
6. **Test keys in `secrets_test.go`:** confirm they were never used anywhere (allowlisted in `.gitleaks.toml`).
7. **Screenshots** listed for a re-shoot, with made-up data.
8. **Sample as a template repo:** publish `examples/notes` as its own GitHub template repo, so "Use this template" replaces copying.
9. **Provider terms** for Claude Code and Codex with a user's own login, and the **name** "shiplog".
10. **A person reviews** the push, gateway, delete and approval code ([security.md §8](tasks/security.md#8-before-the-public-release)).
11. **Commit identity in `CLAUDE.md`** names the maintainer's account: keep it for the maintainer's agents, or move it out of the public file.
12. Carried from milestone 7: GHCR visibility for the local install, the App's token expiry setting, the App owner as install admin, privileged k3s on the user's machine, the draft's default model, Docker Desktop checks, and the manifest's inactive loopback webhook against github.com.
