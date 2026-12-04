# shiplog

What was built, fixed, tested, documented and released, across every repo of a project, derived from GitHub. Stack: Go (`backend/go.mod`) + chi + pgx/v5 + plain SQL migrations · Next.js (`frontend/package.json`) + React 19 + Tailwind v4 · PostgreSQL. MCP server is part of the Go binary (`/mcp`).

Design: [docs/design.md](docs/design.md) · decisions: [docs/discussion-log.md](docs/discussion-log.md) and issue #1 · UI direction and tokens: [docs/design-language.md](docs/design-language.md).

Post-edit hook (`.claude/settings.json`): `.go` → `gofmt -l` + `go vet` on the package; `.ts/.tsx` → `bun x tsc --noEmit` + `bun x vp lint <file>`. Fix errors before the next file.

Run `make check` (Go vet/fmt/tests against the `shiplog-pg` container + frontend lint/typecheck/tests) before pushing.

## Layout

- `backend/pkg/` generic code meant to become a library shared with MindForge: auth/sessions, oauth, db + migrations, httputil, middleware, envconf, mcp transport, secrets. Never import `internal/`, never hard-code shiplog table or env names; take them through config structs.
- `backend/internal/` shiplog: config, GitHub client, sync, classify/link/compare (`core`), reports, MCP tools, API.
- `frontend/shared/` reusable UI, API client, auth shell, theme. No imports from `@/app`, `@/components`, `@/lib` (lint-enforced).

## Git

- Branch from `main`; conventional commit messages and PR titles (CI checks titles).
- Commit as `git -c user.name=nayanjaiswal1 -c user.email=219388445+nayanjaiswal1@users.noreply.github.com commit ...`. Never change git config.
- **No Claude attribution** anywhere: no `Co-Authored-By`, no "Generated with" in commits or PRs.
- Never commit secrets (`backend/.env`, tokens). Never merge, approve or close a PR on the user's behalf; merge only when CI is green.

## Coding rules

1. **Reuse existing code first.** Grep the shared kit (`github.com/nayanjaiswal1/kit`, `@nayanjaiswal1/kit`), `frontend/components` and `frontend/lib` for a helper, component or type before writing one; extend it with a prop or option instead of copying.
   Generic code (HTTP helpers, middleware, crypto, pagination, auth/session/OAuth, MCP transport, UI primitives) goes in kit, not here: PR there, release, bump `backend/go.mod` and `frontend/package.json`. kit is private: CI reads it with the `KIT_DEPLOY_KEY` secret through kit's access action; locally `git config --global url."https://github.com/".insteadOf "ssh://git@github.com/"` and `GOPRIVATE=github.com/nayanjaiswal1/*`.
2. Wrap errors: `fmt.Errorf("context: %w", err)`. Validate input at the boundary, before DB or GitHub calls.
3. Every query is scoped to the owning user. Multi-table writes in one transaction.
4. Lists are paginated (keyset cursors) and bounded. Return `[]`, not `null`.
5. Tests only for logic that can break (classification, linking, compare, sync cursors, sessions). Grep for existing coverage first; DB tests use `pkg/db/dbtest` with `TEST_DATABASE_URL`.
6. Delete what you replace. No dead code, unused exports (`bun x knip`) or unused flags.

## Production-ready from day one

Banned: stub logic, `// TODO` / `FIXME` / `HACK`, commented-out workarounds, dev-only auth bypasses (the local `gh` login is gated on no OAuth + `SHIPLOG_DEV=1` + loopback bind), hard-coded fallback secrets, `panic("not implemented")`. A deliberate simplification is allowed with a `ponytail:` comment naming its ceiling and the upgrade path.

## UI work

For any UI change, load and follow the skills in `.claude/skills/`: `ui-design` (build, reshape or review), and `ai-bug-guard` before and after the change. Use the tokens in `frontend/app/globals.css` and the components in `frontend/shared/ui`; segmented switchers use `.segmented` with the sliding pill and must animate. Every screen has loading, empty (with the next action) and error states, works at 375px and in light and dark mode. Rules in `.claude/rules/frontend-*.md`.
