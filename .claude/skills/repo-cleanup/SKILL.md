---
name: repo-cleanup
description: Clean up git branches, worktrees and WIP leftovers across local and remote machines (including the ideapad box) without losing work. Use when the user says "cleanup", "remove merged branches/worktrees", "push everything", or "merge the leftovers into one PR".
---

# Repo cleanup (the user's way)

Goal: end on the default branch, clean, in sync, with every unmerged commit either merged via one PR or parked on a pushed `wip/` branch. Never `git stash`; never delete a branch with commits that exist nowhere else.

## Steps
1. **Inventory every machine**: Windows repos under `C:\dev` (`find -maxdepth 4 -name .git`), then ideapad over ssh (`ssh nayan@100.88.31.116`, repo `~/mindforge`). `git fetch --prune`, `git worktree prune`, `git branch -vv`.
2. **Classify** with `git-leftovers [repo]` (read-only, in `C:\Users\jaisw\scripts`). Squash merges break `git branch --merged`, so it compares each branch tip to the merged PR's head SHA:
   - tip == PR head or ancestor of default -> safe, delete (`git branch -D`, `git-cleanup.ps1` does this on a schedule).
   - tip ahead of PR head -> EXTRAS: real unmerged commits. Keep.
   - no PR / PR open or closed -> keep.
3. **Fold extras into ONE PR**: new branch from `origin/<default>`, `git cherry-pick -X ours <extra>` (default wins conflicts; the branch is usually older than master). An empty result means master already has it, so drop it. Do not hand-resolve generated files or fixtures.
4. **Park what is left**: push remaining unmerged branches as `wip/<name>` and confirm the remote tip equals the local tip before deleting the local copy.
5. **Delete** folded-in `wip/` branches on origin once the PR contains what mattered. Leave closed-PR branches unless asked.
6. **Never auto-delete** untracked projects with no remote (e.g. `starter-kit`): offer "push to a private repo" or "delete", wait for the answer.
7. **Report**: per repo, what was deleted, kept and why, open PRs, anything needing the user's call. Do not merge the cleanup PR unless told to.

## Gotchas
- The ideapad checkout may be what dev runs from; switching it to master changes the running code. Say so.
- `git branch -d` refuses squash-merged branches; verify with the PR head, then `-D`.
- Helm `--reuse-values` keeps old values even when the chart default changed.
