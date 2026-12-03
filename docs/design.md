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

- **Phase 1:** TypeScript, one npm package: `shiplog mcp`, `shiplog ui` (React + Vite served by a small local Node API), `shiplog <cli commands>`. Auth via the user's existing `gh auth token` or `GITHUB_TOKEN`. Local cache only.
- **Phase 2+:** hosted backend (webhooks, queue, workers, Postgres, row-level tenancy). Postgres replaces the local cache once there are multiple teams and history must persist. Hosted MCP endpoint so remote-only clients (ChatGPT) work.

## 8. MCP surface (phase 1)

Read tools:
- `list_projects`
- `compare_releases(project, from, to)`
- `get_change(pr)` (summary, files, trimmed diff, tests, CI)
- `feature_status(name)`
- `find_gaps(project, range)`
- `release_readiness(project, version)`

Write tools (output goes to GitHub):
- `publish_release_notes(tag, body)` → GitHub Release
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

AI text in the UI: written via MCP and saved to GitHub, the UI displays it. Optional bring-your-own API key enables "Generate" buttons in the UI.

## 11. Phases

| Phase | Scope | Exit check |
|---|---|---|
| 0 Setup | repo scaffold, CI, auth, `shiplog.yml` | `shiplog list` prints projects |
| 1a Core | fetch, classify, link, compare, gaps | MindForge v0.3→v0.4 compare is correct |
| 1b MCP | read tools, prompts, write tools, npm publish | release notes for a real tag written via Claude |
| 1c Test flow | case format, test items, lifecycle Action, JUnit ingest | one full fail → bug → fix → retest cycle |
| 1d UI | compare, test board, run screen, readiness, then the rest | a tester runs a release without touching GitHub UI |
| 2 Live | webhooks, workers, Postgres, auto notes on tag, hosted MCP | updates within a minute of a merge |
| 3 Multi-team | GitHub App, workspaces, OAuth, hosted web app | a second team onboards alone |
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
- Projects v2 needs the `project` token scope (`gh auth refresh -s project`); labels are the fallback
