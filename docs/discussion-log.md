# Discussion log

How the design got to its current shape, in order. Dates: 2026-12-03.

1. **Problem raised.** We ship many features and fixes but have no single track of them. Release notes, product docs, TestRail and automation code are four sources of truth.
   → Proposal: give every feature one ID and have every artifact reference it; generate release notes and a traceability matrix from those links.

2. **"How do we know what is new vs fixed vs changed compared to old?"**
   → Compare two git tags. Commit type (`feat` / `fix`) says fixed vs new; whether the feature existed before says new vs changed; test/doc files in the range say tested/documented. Any two versions can be compared.

3. **"Replace all these tools with a new tool, with GitHub."**
   → GitHub-native mapping: repo = data, tags = versions, Actions = automation, Pages = site, issues = test runs.

4. **"It should auto-update and be queryable."**
   → Dropped the hand-maintained feature registry. The PR is the unit of truth; everything is derived from PRs, tags, issues and CI. Query in plain English through an AI, or SQL.

5. **"New product or part of MindForge?"**
   → New product. MindForge is a learning platform (students); this is engineering tooling (teams). MindForge is the first real user and test data (≈570 commits, tags v0.2–v0.4, conventional PR titles).

6. **"Multiple projects, all metadata, end to end."**
   → Workspace → Project → Repos → Components hierarchy; full metadata table; linking rules; architecture; phases; risks. Multi-team implies Postgres for the hosted phase.

7. **"Phase 1 should let users connect their existing AI to do code → human text."**
   → Phase 1 is an MCP server. Rule: facts from code, prose from the user's AI. No database; GitHub is the store; outputs are written back to GitHub.

8. **"But we need a UI."**
   → Same core, three surfaces: MCP, web UI (`shiplog ui`, local), CLI/Action. AI text reaches the UI by being saved to GitHub; optional BYO API key for in-UI generation.

9. **"How do we see, assign, mark in testing, schedule retest, test flow and test cases?"**
   → Test lifecycle (In dev → Ready for test → In testing → Passed/Failed → Retest → Released), automatic transitions via Action, cases as markdown in the repo, test items as issues, status/date/assignee in GitHub Projects, run screen and test board in the UI.

10. **Repo and tickets created** from this design (milestones per phase).

11. **"Reuse the MindForge code for auth and setup."**
    → Stack changed from a TypeScript npm package to Go (chi, pgx, SQL migrations) + Next.js + Postgres, copied and trimmed from MindForge. Postgres from the start instead of a local cache. The MCP server is in Go and served by the same binary. Generic parts go in `backend/pkg` and `frontend/shared` so they can later become a library shared with MindForge.

12. **"GitHub App install = workspace; repo permissions mirrored; tenant isolation in the database." (#30)**
    → Workspaces with owner/admin/member roles; personal workspace per user holds the existing data. The App install creates or links a team workspace; members are invited by GitHub username. Visibility follows each member's GitHub read access per repo. Isolation by foreign keys and membership-scoped SQL instead of RLS (see design.md §7).

13. **"Live updates: webhooks, workers, Postgres." (#27)**
    → One Postgres job queue (SKIP LOCKED, leases, backoff, dead state) runs every sync, manual, reconcile and webhook-driven, in the server's own workers. Webhooks are verified, deduplicated by delivery id, stored, and turned into coalesced per-repo refreshes that reuse the incremental sync. The agent replay queue keeps its own table: its rows are the test-run history and its claims are gated by browser slots shared with live sessions. The queue stays in shiplog until MindForge needs one.

14. **"One dashboard to run AI agents, a preview for each task, open source, and merge it with shiplog."**
    → A Tasks section plus a separate runner program, the only part that can start containers. Built for many users, projects and machines. Kubernetes first, with a namespace for each task; plain Docker before the public release. The first feature's spec still waits for approval. Each task gets its own data. The runner's machine holds code; the shiplog server still does not. See [tasks/spec.md](tasks/spec.md), [tasks/design.md](tasks/design.md) and [open-source.md](open-source.md).

## Decisions taken

- Separate product, MindForge as first user
- PR = unit of truth, no manual registry
- Facts deterministic, AI writes prose only, bring-your-own AI over MCP
- GitHub is the source of truth; Postgres holds the synced copy and derived links
- Go backend + Next.js + Postgres, auth and setup reused from MindForge (replaces the earlier TypeScript/npm plan)
- Private repo until the license decision is made

## Still open

See [design.md §13](design.md#13-open-decisions).
