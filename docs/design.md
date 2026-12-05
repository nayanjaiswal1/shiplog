# shiplog design

## 1. Problem

Teams ship many features and fixes, but the record of them is split across tools that each restate the same thing in their own words:

- release notes / changelog
- product documentation
- a test-management tool (TestRail) for manual cases and runs
- automation code and CI results

These drift apart. Nobody can quickly answer: *what shipped in this version, compared with the last one, is it tested, is it documented, is it ready to release?*

## 2. Principles

1. **Nothing maintained by hand.** The pull request is the unit of truth; everything is derived from PRs, tags, issues and CI runs.
2. **Facts from code, prose from AI.** Which PR is in which release, whether a test exists, whether CI passed: computed deterministically. The AI only writes human language on top, so it cannot invent facts.
3. **Bring your own AI.** Users connect the AI they already use (Claude, Cursor, VS Code Copilot) over MCP. No model cost for shiplog.
4. **GitHub is the store.** Outputs go back to GitHub (Releases, PRs, issues, files in the repo, Projects fields). Phase 1 has no database.
5. **Metadata only.** Source code is never stored.

## 3. Concepts

```
Workspace (team / GitHub App install)
 └─ Project (a product)
     ├─ Repos (one or many)
     │   └─ Components (path globs inside a monorepo)
     ├─ Releases (project version = tags of its repos)
     ├─ Features (grouped from PRs automatically)
     ├─ Changes (PRs / commits)
     ├─ Issues (bugs / requests)
     ├─ Automated tests + Manual test cases
     ├─ Test items (one feature in one release) + per-case results
     ├─ Docs (pages)
     └─ Deployments (version per environment)
```

Projects and their repos are declared in `shiplog.yml`:

```yaml
projects:
  mindforge:
    repos: [nayanjaiswal1/lms]
  other-product:
    repos: [org/api, org/web]
```

## 4. Metadata captured

| Entity | Fields | Source |
|---|---|---|
| Project | name, repos, components, owners | `shiplog.yml` |
| Repo | name, default branch, language, topics | GitHub API |
| Change (PR) | number, title, type (feat/fix/refactor/perf/docs/chore), scope, breaking, author, reviewers, labels, created/merged at, lead time, files (code/test/doc/config), +/- lines, linked issues, merge SHA | PR API / webhook |
| Commit | SHA, message, author, PR, time | git / push |
| Feature | key, title, status, first shipped version, PRs, tests, docs | derived (scope, label, parent issue, path) |
| Issue | number, type, severity, labels, opened/closed, fixing PR, fixed-in version | issues API |
| Release | version, tag per repo, date, PRs, notes, previous version | tags / releases |
| Automated test | id (file + name), kind (unit/integration/e2e), feature, added in PR, flakiness | JUnit reports from CI |
| Test result | test, run, status, duration, commit, PR | workflow runs + artifacts |
| Manual test case | id, title, steps, expected, feature, priority, automated link | `testcases/**.md` in repo |
| Test item | feature, release, assignee, status, test date, build, retest count, per-case results | GitHub issue + Projects fields |
| Doc page | path, title, feature, last updated PR, stale | `docs/**` + optional frontmatter |
| Deployment | environment, version, time, status | deployments API |
| People | login, role, owned areas | API + CODEOWNERS |

## 5. Linking rules (zero config, overridable in `shiplog.yml`)

| Link | Rule |
|---|---|
| PR → feature | conventional-commit scope, `feature:` label, parent issue/epic, or touched path |
| PR → bug | closing keywords (`fixes #123`) |
| PR → tests | test files changed in the PR + tests run in its CI |
| PR → docs | doc files changed in the PR |
| PR → release | merge commit between two tags; always link by PR number (works for squash and merge) |
| Test → feature | path matches feature area, or explicit `@feature` tag |
| Release → deployment | deployment SHA matches tag |

## 6. "What is new vs fixed vs changed"

Comparing two versions is a diff between two tags:

| Question | Signal |
|---|---|
| New | `feat` PRs for a feature with no earlier shipped PR |
| Fixed | `fix` PRs (and the bugs they close) in the range |
| Changed | `feat` / `refactor` / `perf` PRs for an already shipped feature |
| Removed | feature deprecated / paths deleted / breaking change marker |
| Tested | tests added/changed in those PRs + CI results at the tag |
| Documented | doc files changed in those PRs |

Any two versions can be compared (e.g. `v0.2.0 → v0.4.0` = what an old customer gets by upgrading). Multi-repo projects merge the ranges of each repo.

## 7. Architecture

```
            shiplog core (GitHub fetch + classify + link)
           /                  |                     \
     MCP server            Web UI                  CLI / Action
 (user's AI: questions,  (dashboards, compare,   (CI: release notes,
  writing prose)          test runs, readiness)   test-flow automation)
```

All three read the same facts, so the AI and the UI never disagree.

- **Stack (decided 2026-12-03, replaces the TypeScript/npm plan):** Go backend (chi, pgx, plain SQL migrations), Next.js web UI, Postgres from day one. Auth and setup are reused from MindForge: rotating refresh-token sessions, CSRF double-submit, GitHub OAuth with a one-time exchange token, AES-GCM vault for the user's GitHub token. The MCP server is part of the Go binary (Streamable HTTP at `/mcp`, bearer tokens per user).
- **Code layout:** generic code that MindForge and shiplog will share later lives in `backend/pkg/...` (auth/session, oauth, db + migrate runner, httputil, middleware, envconf, mcp transport, secrets) and in `frontend/shared/` (UI primitives, API client, auth shell). These import nothing shiplog-specific; table and env names come in through config structs. shiplog-specific code (projects, sync, classify, link, compare, MCP tools) lives in `backend/internal/` and the rest of `frontend/`.
- **Sync:** incremental GitHub fetch into Postgres (PRs + files, semver tags + compare commits, issues, CI runs at tags) with `since` cursors and ETags; classification and links are recomputed from stored rows after each sync. Every sync is a job in a Postgres queue (`jobs`: `FOR UPDATE SKIP LOCKED` claims, leases renewed while running, exponential backoff, `dead` after the last attempt; same kind+key jobs coalesce while queued and never run together), run by `SHIPLOG_SYNC_WORKERS` workers in each server process, so syncs survive restarts and scale with replicas.
- **Live updates (phase 2, #27):** GitHub App webhooks arrive at `/api/github/webhook`, are HMAC-verified, recorded once per `X-GitHub-Delivery` in `github_deliveries` (30 days) and answered without calling GitHub. In the same transaction each event queues a refresh of the facts it can change, for the repo's projects in the workspaces linked to that installation: merged PR closed/edited/labeled → PRs; tag push, tag create/delete, release → tags and their CI runs; issues → issues; completed `workflow_run`/`check_suite` → CI runs; `installation_repositories` added → full repo sync; `member`/`repository` → that repo's mirrored access goes stale. Refreshes reuse the incremental sync (cursors, ETags) and relink only the repo. Open PRs are not facts, so `opened`/`synchronize` change nothing. A reconcile loop queues a full sync of App-linked projects not synced within `SHIPLOG_RECONCILE_EVERY` (6h) as the safety net for missed deliveries. Personal workspaces (no App) still sync by hand.
- **Workspaces (phase 3, #30):** every project and MCP token belongs to a workspace; each user gets a personal one (migration 004 moved existing data there). A team workspace is created by hand or by installing the GitHub App, whose Setup URL links the installation after checking the installer administers the account. Roles: owners and admins manage projects, repos and people; members read, sync and run QA; only owners grant ownership. The active workspace lives on `users.active_workspace_id`, not a cookie. Isolation is in the database schema and queries rather than RLS: workspace foreign keys, membership-scoped SQL on every read, and `mcp_tokens(workspace_id, user_id)` referencing the membership with cascade, so a removed member's tokens die with it. RLS would need a per-request transaction and session variable across every store and background job, and the dev/test role bypasses it as a superuser.
- **Mirrored repo access:** a user sees a project only if they can read every repo in it on GitHub, checked with their own token and cached in `repo_access` for 15 minutes. With the App linked, syncs use installation tokens (App JWT, cached until 5 minutes before expiry) and repos outside the installation cannot be added. Installation webhooks (deleted, suspend, unsuspend) arrive at `/api/github/webhook`; other events drive live updates (below).
- **Hosted MCP (#29):** remote-only clients (ChatGPT, claude.ai) reach `/mcp` through an OAuth 2.1 authorization server in the Go binary (`internal/mcpauth`), served on the app origin (Next rewrites `/.well-known/*` and `/oauth/{token,register,revoke}`). A 401 from `/mcp` carries `WWW-Authenticate: Bearer resource_metadata=...` (RFC 9728); server metadata (RFC 8414), open dynamic client registration (RFC 7591, public clients only, redirect URIs exact-match and https except loopback, a global hourly cap, never-granted registrations pruned after a day), authorization code + PKCE S256 only, RFC 8707 resource checked at authorize, token and every MCP call. The consent page (`/oauth/authorize`, the sign-in shell) lets the user pick one workspace; the grant references the membership, so leaving the workspace kills it. Access tokens (`shpa_`, 1h) and refresh tokens (`shpr_`, 30 days) are stored as hashes; each refresh rotates both, and replaying a rotated-away refresh token deletes the grant. Revocation is RFC 7009 or "Connected apps" in Settings, MCP access. Personal `shp_` bearer tokens keep working beside it. GitHub sign-in keeps `?next=` through a short-lived cookie so the consent page survives a login.
- **Hosted app (#31):** two images from CI (Go binary with headless Chrome, Next.js standalone), three Deployments: the API (`shiplog serve`, one replica because live agent sessions and AI test runs are in-process), workers (`shiplog worker`, sync jobs and test replays, any number) and the web app (any number). The ingress sends the API's paths straight to Go; the Next rewrites cover single-entry setups. `SHIPLOG_PUBLIC_URL` is the one origin (OAuth callback, MCP resource, App URLs), required and https once the server binds beyond loopback. Per-IP limits on sign-in, OAuth register/token and webhooks are in memory per process (`internal/ratelimit`), keyed by the client IP from `X-Forwarded-For` of `SHIPLOG_TRUSTED_PROXIES` only. Setup: [hosting.md](hosting.md).
- **Local dev login:** when no OAuth app is configured, `SHIPLOG_DEV=1` and the server is bound to localhost, "Sign in with local gh CLI" uses `gh auth token`.

## 8. MCP surface (phase 1)

Read tools:
- `list_projects`
- `compare_releases(project, from, to)`
- `get_change(pr)` (summary, files, trimmed diff, tests, CI)
- `feature_status(name)`
- `find_gaps(project, range)`
- `release_readiness(project, version)`

Write tools (output goes to GitHub):
- `release_notes(project, tag, repo?)` → deterministic notes, stored per tag; publishing to the GitHub Release is done from the UI or on tag
- `open_docs_pr(files)` → PR for human approval
- `save_test_cases(feature, cases)` → `testcases/**.md` via PR
- `create_test_run(release)` → test items

Prompts: `/release-notes`, `/feature-doc`, `/test-cases-from-pr`, `/what-changed`, `/retest-plan`.

Large diffs: tools return summaries and trimmed diffs; the AI asks for per-PR detail when needed.

## 9. Test flow (TestRail replacement)

### Lifecycle

```
In dev → Ready for test → In testing → Passed ──▶ Released
                              │
                              └─▶ Failed → bug filed → fix merged → Retest scheduled → In testing …
Blocked (any stage, with reason)
```

### Automatic transitions (GitHub Action)

| Event | Transition |
|---|---|
| Feature PR merged | → Ready for test; test item created with the feature's cases |
| Deployed to staging | test item gets build/version |
| All cases pass | → Passed |
| Any case fails | → Failed; bug issue auto-filed (steps, expected vs actual, links) |
| Fix PR for that bug merged | → Retest scheduled, same tester |
| Release tagged | → Released, version stamped |

Manual: assign tester, set test date, mark each case, mark blocked.

### Storage

| Thing | Where |
|---|---|
| Test case | `testcases/<feature>/<case>.md` in the repo (reviewed in PRs) |
| Test item | GitHub issue `Test: <feature> · <version>` |
| Status, test date, build, retest count | GitHub Projects v2 fields (labels as fallback) |
| Per-case results | structured table in the test item, written by the shiplog UI |
| Automated results | CI reports; cases with `automated:` fill themselves |

Test case format:

```md
---
id: TC-auth-012
feature: account-switcher
priority: high
automated: e2e/auth/switch.spec.ts > "switches account"
---
## Steps
1. Sign in with two accounts
2. Switch from the avatar menu
## Expected
Dashboard shows the second account, no re-login
```

## 10. UI screens

1. Projects: repos, latest release, open gaps
2. Releases: timeline per project, environments
3. Compare: any two versions → new / fixed / changed / removed with tests + docs
4. Feature page: PRs, tests, manual cases, docs, first shipped version
5. Coverage / gaps matrix
6. Test board: kanban by status; filter by release, tester, priority
7. My queue: tester's assigned items by date
8. Run screen: step-through cases; pass / fail / blocked / skip, notes, screenshot; fail → pre-filled bug
9. Schedule / calendar: test dates, retests, overdue
10. Release readiness: go / no-go summary
11. Case library: edit cases (saved as PR), "generate from PR"
12. Change detail: PR summary, file classes, CI
13. Release notes: per tag; generate, AI polish, publish to the GitHub Release (never over a hand-written one unless allowed), history

Release notes on tag: a tag that a sync finds for the first time (not on the repo's first sync) queues a `release_notes` job in the same transaction. The job waits for running syncs, renders the notes from the compare with the previous semver tag (same facts give the same bytes), and publishes them when the project opted in. shiplog marks its releases with `<!-- shiplog:release-notes -->`; a release without the marker is a person's.

AI text in the UI: written via MCP and saved to GitHub, the UI displays it. Optional bring-your-own API key enables "Generate" buttons in the UI.

## 11. Phases

| Phase | Scope | Exit check |
|---|---|---|
| 0 Setup | repo scaffold, CI, auth (GitHub OAuth + local gh login), `shiplog.yml`, Postgres | sign in and list projects |
| 1a Core | fetch, classify, link, compare, gaps | MindForge v0.3→v0.4 compare is correct |
| 1b MCP | read tools, prompts, write tools | release notes for a real tag written via Claude |
| 1c Test flow | case format, test items, lifecycle Action, JUnit ingest | one full fail → bug → fix → retest cycle |
| 1d UI | compare, test board, run screen, readiness, then the rest | a tester runs a release without touching GitHub UI |
| 2 Live | webhooks, job queue, auto notes on tag, hosted deploy | updates within a minute of a merge |
| 3 Multi-team | GitHub App, workspaces, hosted web app | a second team onboards alone |
| 4+ Product | deployments, metrics, AI doc PRs, TestRail/Jira import, Slack, billing | driven by users |

## 12. Risks

| Risk | Handling |
|---|---|
| Poor PR titles → poor classification | enforce title format in CI; fall back to labels and paths |
| API rate limits on backfill | incremental fetch, ETags, rate-limit aware |
| Monorepo vs many repos | components = path globs; same model |
| Squash vs merge commits | link by PR number |
| Flaky tests | track flakiness, exclude from gaps |
| Customer code privacy | metadata only, read-only scopes where possible |
| AI-generated queries | read-only role, server-side tenant filter, row limits |
| Large diffs vs AI context | summaries + trimmed diffs, fetch on demand |

## 13. Open decisions

- Name (working: shiplog)
- License: open source or closed / paid
- Second pilot team besides MindForge (ideally one that uses TestRail today)
- When to extract `backend/pkg` and `frontend/shared` into a library shared with MindForge
- Projects v2 needs the `project` token scope (`gh auth refresh -s project`); labels are the fallback
