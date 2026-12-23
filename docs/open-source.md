# Open-source checklist

The repo stays private until every "must" is done. Building can continue meanwhile.

## Must, before going public

- [ ] **Decide what happens to `kit`.** shiplog and MindForge both depend on it, and it is private, so nobody else can build shiplog. Recommended: **make `kit` public** under the same licence. shiplog uses it throughout the backend and the UI, so copying it in would leave two versions to maintain. For now (owner decision of 2026-12-23) kit stays private: CI reads it with the `KIT_DEPLOY_KEY` deploy key, and MindForge previews with the `KIT_READ_TOKEN` project secret ([config.md](tasks/config.md#private-packages-kit_read_token)). Going public still needs this decided.
- [ ] **Remove MindForge data.** `backend/internal/core/testdata/lms.json` and `lms-CHANGELOG.md` hold real PR titles and file paths from the MindForge repo, and stay in git history after deletion. Replace them with made-up data. Check `docs/screenshots` too.
- [ ] **Decide about history.** Publishing the current repo publishes all old commits and branches. Recommended: publish a fresh repo with a clean first commit and keep the old one private.
- [ ] **Secret scan** of exactly what will be published, for shiplog and `kit`. First scan, 2026-12-21, gitleaks over all branches: 6 matches in shiplog and 2 in `kit`, all in `secrets_test.go` (test keys). Confirm those keys were never used anywhere, then add them to an allowlist. Run the scan in CI.
- [ ] **Licence.** Apache-2.0, decided on 2026-12-23; [`LICENSE`](../LICENSE) holds the full text. No header in each file: the Apache licence does not require one. Still to do: check that dependencies allow it, and give `kit` a licence if it goes public.
- [ ] **Two ways to install**: Kubernetes files for web, API, runner and Postgres, and one command with Docker Compose for people without a cluster. Progress (milestone 7): the one command exists (`deploy/local/install.sh`, [install.md](install.md)), with the runner in a local k3s and a CI job that installs, re-installs and removes it; it still needs readable images (see "Public images") or read access to `kit` for `--build`, and a check on Docker Desktop for macOS and Windows. The Kubernetes files still lack Postgres for the API.
- [ ] **Sign-in for self-hosters** without the maintainer's GitHub App: a guided way to create their own. Progress (milestone 7): the local install opens a setup page that creates the App through GitHub's app manifest flow; open until it is proven end to end with a real GitHub account, and the App's "Expire user authorization tokens" setting still has to be turned off by hand.
- [ ] **Public images** on GHCR, or build locally by default.
- [ ] **`SECURITY.md`**: how to report a problem, and what container isolation does not protect against.
- [ ] **Move personal deployment files out**: `deploy/deploy-k3s.sh`, `deploy/k8s/k3s` (they name `shiplog.sadhaklab.in` and the ideapad) and the machine-specific `.claude/skills/repo-cleanup`.
- [ ] **CI without private access**, so a contributor's PR can pass.
- [ ] **Check provider terms** for running Claude Code and Codex with a user's own login.
- [ ] **Check the name** "shiplog" for conflicts.

## Should

- [ ] `CONTRIBUTING.md`, issue templates, code of conduct
- [ ] A small sample project that shows a full-stack preview
- [ ] README: what it is, one picture, install, first task
- [ ] Telemetry: none
- [ ] How to add a coding agent or data service, with the contract tests

## How a stranger will use it

The goal. **None of this works yet.**

1. Clone the repo and run one command. It needs only Docker. People with a Kubernetes cluster use the install files instead.
2. Open `localhost`. A setup page creates their own GitHub App in a few clicks, using GitHub's app manifest flow, and signs them in.
3. Add their own Claude or Codex key.
4. Pick a repo. The AI drafts `.shiplog/preview.yml`; they approve it.
5. Write the first task and open its preview. A sample project is there to try first.

Their code, keys and data stay on their machine, apart from what goes to GitHub and to the AI provider they chose. They never need the maintainer's server.

Blocking this today: `kit` is private and the images are not public, so step 1 needs access the maintainer gives; the one command and the guided GitHub setup exist (milestone 7) but are not yet proven on Docker Desktop or with a stranger's account.

## Decisions for the owner

1. Make `kit` public, or copy it into shiplog? (Private for now, 2026-12-23.)
2. Fresh public history, or publish the existing one?
3. ~~Apache-2.0?~~ Yes, decided on 2026-12-23.
