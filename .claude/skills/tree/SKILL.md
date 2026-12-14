---
name: tree
description: Run a task as a tree. Split into branches, run each branch in an isolated subagent, merge only short summaries back. Use when the user says /tree, "split this task", "branch", or when a task has 2+ independent parts or a side issue (small bug, lookup) that would pollute the main context.
---

# Tree flow

The main context is the trunk. It holds only: the goal, the plan, and one-line branch results. Work happens in branches.

## Steps

1. **Split.** Write the plan as a list of branches. Each branch = one goal, one done-check, files it may touch. Mark each `independent` or `depends on <n>`.
2. **Branch.** One subagent per branch. Always set `model` (haiku = read/search/small edit, sonnet = feature/bug 1-4 files, opus = plan/review only). Independent branches go in one parallel call. Each prompt must be self-contained: goal, files, done-check, and "reply in max 5 lines: result, files changed, open issues".
3. **Side issues.** A small bug or question found mid-task is never fixed in the trunk. Spawn a haiku/sonnet branch, take the one-line result, move on.
4. **Merge.** Per branch, keep only the summary line in the trunk. If branches touched the same file, resolve the conflict in the trunk, or run those branches sequentially. Never paste branch output into the trunk.
5. **Prune.** If a branch fails twice, stop it, record `blocked: <why>` and continue other branches. Do not debug it in the trunk.
6. **Push summary.** End with a table: `branch | model | result | files`. Then one line on what is next. Offer `/compact` if the trunk is long.

## UI state

Keep `<cwd>/.tree/tree.json` current (rewrite the whole file) after the split and after every branch change: `{"goal": "...", "nodes": [{"id": "1", "parent": null, "title": "...", "model": "sonnet", "status": "pending|running|done|failed|blocked", "summary": "<one line>", "files": []}]}`. Side-issue branches use the branch they came from as `parent`. The user views it with `tree-ui` (run in the project dir).

The user edits `context` (top level = shared for all branches, per node = for that branch) and `status` in the UI. Before every rewrite, re-read the file and keep their `context`/`status` edits. Before spawning a branch, read the file and put the top-level `context` plus that node's `context` in the branch prompt.

## Rules

- Trunk never edits code. Branches do.
- Max depth 1 (branches do not spawn branches) unless the user asks.
- No plan, no branches: a single small task just does it directly, no tree.
