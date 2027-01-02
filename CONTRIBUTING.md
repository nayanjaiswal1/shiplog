# Contributing to shiplog

Thanks for helping. This page covers the developer setup, the layout, the rules the code follows
and how to send a change. Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).

**Security problems** do not go in issues or pull requests: see [SECURITY.md](SECURITY.md).

## Before you start: kit is private

shiplog's backend and web app depend on `kit` (`github.com/nayanjaiswal1/kit` and
`@nayanjaiswal1/kit`), a shared library that is **private** today. What that means for you:

- Without read access to kit, `go build`, `bun install` and every CI job except `hygiene` fail.
  Changes to docs and other files can still be proposed and reviewed.
- With access (ask the maintainer), point git at HTTPS and mark kit's module path as private:

  ```sh
  git config --global url."https://github.com/".insteadOf "ssh://git@github.com/"
  export GOPRIVATE='github.com/nayanjaiswal1/*'
  ```

- CI reads kit with the `KIT_DEPLOY_KEY` secret, which pull requests from forks do not get.

Whether kit goes public is an open decision ([open-source checklist](docs/open-source.md)).

## Developer setup

Needs Go (version in `backend/go.mod`), Bun 1.4+, Docker (for Postgres), `openssl` and the GitHub CLI.
Every command below is a target of the [Makefile](Makefile).

```sh
make db            # throwaway Postgres "shiplog-pg" on 127.0.0.1:55432
make env           # writes backend/.env with fresh secrets (never commit it)
make dev-backend   # API on 127.0.0.1:8080, runs migrations on start
make dev-frontend  # web UI on http://localhost:3000
make test          # Go tests (DB tests use the same Postgres) + frontend tests
make lint          # go vet, gofmt, frontend lint and typecheck
make check         # lint + test: run it before you push
make db-rm         # remove the Postgres container and its data
```

`make testsite` runs a small test shop for the browser agent on `127.0.0.1:3999`.

### Sign-in during development

- **Local:** with `SHIPLOG_DEV=1`, no OAuth app configured and the API bound to localhost, the
  login page offers "Sign in with local gh CLI" (it uses `gh auth token`).
- **GitHub OAuth:** create an OAuth app (GitHub, Settings, Developer settings, OAuth Apps) with the
  callback URL `http://localhost:3000/api/auth/github/callback`, then set
  `SHIPLOG_GITHUB_CLIENT_ID` and `SHIPLOG_GITHUB_CLIENT_SECRET` in `backend/.env`. Configuring
  OAuth turns the local login off.
- **GitHub App:** see `.env.example` and [docs/hosting.md](docs/hosting.md) for the App settings
  and permissions.

### Projects and MCP

Create a project in the UI, add repos (`owner/name`), press **Sync now**, then **Compare** two
version tags. Projects can also be imported from a `shiplog.yml` (see `shiplog.example.yml`;
check one with `go run ./cmd/shiplog check ../shiplog.yml` from `backend/`).

For MCP, create a token under **MCP access**, then for Claude Code:

```sh
claude mcp add --transport http shiplog http://localhost:3000/mcp --header "Authorization: Bearer <token>"
```

### Tasks and previews

Previews and coding agents need a Kubernetes cluster and a runner. The simplest is the local
install, `deploy/local/install.sh --build` ([docs/install.md](docs/install.md)). The pieces:
[deploy/runner](deploy/runner/README.md), and the design in [docs/tasks](docs/tasks/design.md).

## Layout

- `backend/cmd/` binaries: `shiplog` (`serve`, `worker`, `local-runner`, `check`),
  `shiplog-runner` (the preview runner), `testsite` (the browser agent's test shop).
- `backend/internal/` shiplog: config, GitHub client, sync, classify/link/compare (`core`),
  reports, MCP tools, API, tasks (`tasks`), setup, coding agents (`coding`), previews (`preview`).
- `backend/pkg/` generic packages; they never import `internal/`.
- `frontend/app/` the Next.js pages; `frontend/shared/` reusable UI, API client and auth shell
  (no imports from `@/app`, `@/components`, `@/lib`).
- `deploy/` images, Kubernetes files, the runner, the agent and the local install.
- `docs/` everything written down ([index](docs/README.md)); `openspec/changes/` the spec, contract
  and task list of each milestone.

## Coding rules

1. **Reuse first.** Look in kit, `frontend/components` and `frontend/lib` for a helper before
   writing one; extend it instead of copying. Generic code (HTTP helpers, auth, pagination, UI
   primitives) belongs in kit.
2. **Wrap errors** with context: `fmt.Errorf("context: %w", err)`. Validate input at the boundary,
   before any database or GitHub call.
3. **Scope every query** to its owner (user or workspace). Writes to several tables go in one
   transaction.
4. **Lists are paginated** (keyset cursors) and bounded, and return `[]`, never `null`.
5. **Tests for logic that can break.** Look for existing coverage first.
6. **Delete what you replace.** No dead code, unused exports or unused flags.
7. **Production-ready from the first commit:** no stub logic, no `TODO`/`FIXME`/`HACK`, no
   commented-out workarounds, no dev-only auth bypasses, no hard-coded fallback secrets. A deliberate
   simplification is allowed with a `ponytail:` comment naming its limit and the upgrade path.
8. **UI:** use the tokens in `frontend/app/globals.css` and the components in `frontend/shared/ui`.
   Every screen has loading, empty and error states, works at 375 px wide and in light and dark
   mode. Rules: `.claude/rules/frontend-*.md`.
9. **Never commit secrets** (`backend/.env`, tokens, keys).

## Tests

- `make test` runs everything. Database tests use kit's `db/dbtest` with `TEST_DATABASE_URL`
  (the Makefile sets it to the `make db` container); without it they are skipped.
- Tests that need a real cluster carry `//go:build cluster`. They must still compile:
  `go vet -tags=cluster ./...` from `backend/`. CI runs them in a k3s cluster
  (`go test -tags=cluster ./internal/preview/...`).
- A bug fix comes with a test that fails without it.

## Commits and pull requests

- Branch from `main`. One change per pull request, small enough to review in one sitting.
- Commit messages and pull request titles follow
  [Conventional Commits](https://www.conventionalcommits.org/): `type(scope): summary`, where type
  is one of `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`,
  `revert`. CI checks the title.
- Fill in the pull request template: what and why, how you checked it, docs or spec updated.
- A change that alters behaviour updates its spec or docs in the same pull request. When a spec in
  `openspec/` is wrong, change it there and say why.
- Code that touches credentials, push, delete, approval or network rules is reviewed by a person.

## Licence

By contributing you agree that your contribution is licensed under [Apache-2.0](LICENSE).
