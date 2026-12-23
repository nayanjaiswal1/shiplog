# shiplog

One place to see what was built, fixed, tested, documented and released, across every repo of every project, derived automatically from GitHub.

Replaces the separate sources of truth teams usually keep: release notes, product docs, a test-management tool (e.g. TestRail) and scattered automation results.

- **Facts come from code.** PRs, tags, issues and CI runs are read from GitHub and classified/linked deterministically.
- **Prose comes from your own AI.** shiplog ships an MCP server; Claude, Cursor or Copilot turn the facts into release notes, docs and test cases.
- **GitHub stays the source of truth.** shiplog syncs it into Postgres; outputs are written back as Releases, PRs, issues and repo files.
- **A UI for everyone else.** Compare versions, test board, run screen, release readiness.

Status: MVP (auth, projects, GitHub sync, compare, MCP read tools). See [docs/design.md](docs/design.md) and the [discussion log](docs/discussion-log.md). Work is tracked in issues by milestone.

## Screens

| Compare | Project |
|---|---|
| ![Compare two releases](docs/screenshots/compare-features-desktop-light.png) | ![Project with release timeline](docs/screenshots/project-desktop-dark.png) |

Every screen at desktop and mobile width, light and dark: [docs/screenshots](docs/screenshots). Design notes: [docs/design-language.md](docs/design-language.md).

## Install

One command runs shiplog with its preview runner in Docker on your machine (Docker with 6 GiB
of memory and Compose 2.20+; everything on `127.0.0.1`):

```sh
deploy/local/install.sh            # add --build to build the images from this checkout
```

It prints a link to the setup page, which creates your own GitHub App. Requirements, first
run, upgrades and uninstall: [docs/install.md](docs/install.md).

## Run it locally

Needs Go 1.26+, Bun 1.4+, Docker (for Postgres) and the GitHub CLI.

```sh
make db            # throwaway Postgres "shiplog-pg" on 127.0.0.1:55432
make env           # writes backend/.env with fresh secrets (never commit it)
make dev-backend   # API on 127.0.0.1:8080, runs migrations on start
make dev-frontend  # web UI on http://localhost:3000
make test          # Go tests (DB tests use the same Postgres) + frontend tests
make db-rm         # remove the Postgres container
```

To host it (images, Kubernetes manifests, GitHub OAuth/App setup, every env var): [docs/hosting.md](docs/hosting.md).

### Sign-in

- **Local:** with `SHIPLOG_DEV=1`, no OAuth app configured and the API bound to localhost, the login page offers "Sign in with local gh CLI" (uses `gh auth token`).
- **GitHub OAuth:** create an OAuth app at GitHub → Settings → Developer settings → OAuth Apps with callback URL `http://localhost:3000/api/auth/github/callback`, then set `SHIPLOG_GITHUB_CLIENT_ID` and `SHIPLOG_GITHUB_CLIENT_SECRET` in `backend/.env`. shiplog asks for the `repo`, `read:user` and `read:org` scopes. Configuring OAuth turns the local login off.
- **GitHub App (optional, for teams):** register an app, then set `SHIPLOG_GITHUB_APP_ID`, `_SLUG`, `_PRIVATE_KEY` and `_WEBHOOK_SECRET` (see `.env.example` for the Setup URL and webhook, and [docs/hosting.md](docs/hosting.md#2-github-app-optional-team-workspaces-and-live-updates) for the permissions: tasks need Contents and Pull requests with write access). Installing it on an org creates a team workspace that syncs with installation tokens; members see only the projects whose repos they can read on GitHub.

### Projects

Create a project in the UI, add repos (`owner/name`), press **Sync now**, then **Compare** two version tags. Projects can also be imported from a `shiplog.yml` (see `shiplog.example.yml`; validate with `go run ./cmd/shiplog check ../shiplog.yml` from `backend/`).

### MCP

Create a token under **MCP access**, then for Claude Code:

```sh
claude mcp add --transport http shiplog http://localhost:3000/mcp --header "Authorization: Bearer <token>"
```

Tools: `list_projects`, `compare_releases`, `get_change`, `feature_status`, `find_gaps`, `release_notes`. Prompts: `release-notes`, `what-changed`, `retest-plan`, `feature-doc`, `test-cases-from-pr`.

### Layout

- `backend/pkg/` generic packages (sessions, OAuth, DB + migrations, HTTP helpers, MCP transport). No shiplog imports.
- `backend/internal/` shiplog: config, GitHub client, sync, classify/link/compare, MCP tools, API.
- `frontend/shared/` reusable UI, API client and auth shell. No shiplog imports.

## Licence

[Apache-2.0](LICENSE). The repo is private until the [open-source checklist](docs/open-source.md) is done.
