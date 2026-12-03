# shiplog

One place to see what was built, fixed, tested, documented and released, across every repo of every project, derived automatically from GitHub.

Replaces the separate sources of truth teams usually keep: release notes, product docs, a test-management tool (e.g. TestRail) and scattered automation results.

- **Facts come from code.** PRs, tags, issues and CI runs are read from GitHub and classified/linked deterministically.
- **Prose comes from your own AI.** shiplog ships an MCP server; Claude, Cursor or Copilot turn the facts into release notes, docs and test cases.
- **GitHub stays the store.** Outputs are written back as Releases, PRs, issues and repo files. No separate database in phase 1.
- **A UI for everyone else.** `shiplog ui` serves dashboards: compare versions, test board, run screen, release readiness.

Status: design. See [docs/design.md](docs/design.md) and the [discussion log](docs/discussion-log.md). Work is tracked in issues by milestone.
