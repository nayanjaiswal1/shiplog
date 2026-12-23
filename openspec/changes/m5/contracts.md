# Milestone 5 contract: GitHub PRs with preview links

Status: binding for the pieces of milestone 5. Change this file first, in the same PR, and say why. Sources: [design §1, §4, §11, §12, §15](../../../docs/tasks/design.md), [security §4, §6](../../../docs/tasks/security.md), [spec §6.3, §6.5, §10.3, §11, §12](../../../docs/tasks/spec.md), milestones [1a](../run-project-preview/contracts.md) to [4](../m4/contracts.md).

Written and committed with this file (the pieces must not change them without changing this file):

| File | What |
|---|---|
| `backend/internal/store/migrations/015_tasks_m5.sql` | All schema of the milestone (§2) |
| `backend/internal/runnerapi/m5.go` (+ test), `Task.Push`, `Task.Fork` in `protocol.go` | Runner protocol (§5) |
| `backend/internal/gitprovider/gitprovider.go` | `Provider`, `Factory`, `PR`, `PRInput`, `PushToken`, errors (§4) |
| `backend/internal/gitprovider/gitprovidertest/fake.go` (+ test) | In-memory `Fake` provider for API tests |
| `deploy/data/postgres.yaml`, `deploy/data/README.md`, tests naming the shared server's major | Postgres 17 (`postgres:17.7-bookworm`) for deploy/data (owner decision 2026-12-23) |

## 1. Owner decisions applied (2026-12-23)

- Postgres for `deploy/data` is 17, pinned to an exact tag (`postgres:17.7-bookworm`). Tests and docs that named the shared server's 16 now say 17.
- MinIO stays (its S3 and admin API are what `preview/data` uses), pinned to the last community release, reachable only inside the cluster behind its NetworkPolicy, with a `ponytail:` note naming the upgrade path (an image built from source, or another S3 server with the same admin API).
- Toolchain image `ghcr.io/nayanjaiswal1/shiplog-toolchain`, tags `:main` and `:sha-<short>`, built by CI on main.
- kit stays private; MindForge previews read it through the `KIT_READ_TOKEN` project secret.
- Licence Apache-2.0: a `LICENSE` file, headers only where the docs require them.
- Nothing is published, pushed or made public by this milestone's build.

## 2. Schema (`015_tasks_m5.sql`, the only migration)

- `tasks.kind` also takes `'pr'`: the preview of a PR opened elsewhere. Check `tasks_pr_kind_check`: a `pr` task has `pr_number`, no agent, no creator, type `full`. Its `ref` is `pull/<number>` (so it never matches the base branch: no shared prepared archive, no `prepare.secrets`).
- New `tasks` columns: `branch`, `pr_number`, `pr_url`, `pr_state` (`'' | open | closed | merged`), `pr_head_sha`, `pr_fork`, `pr_approved_sha`, `pr_approved_by`, `pr_comment_id`, `work_head`, `changes` (JSONB array of `runnerapi.FileChange`, ≤ 256 KiB), `changes_truncated`, `pushed_work_head`, `pushed_sha`.
- Indexes: one running preview per `(project_id, repo, pr_number)` of kind `pr`; a PR belongs to one task of a workspace for ever (`tasks_task_pr_idx`); an open task's `branch` is unique per `(workspace_id, repo)`; lookup `(repo, pr_number)`.
- `projects.pr_previews BOOLEAN DEFAULT false`.
- `task_pushes`: one row per push request; `status queued|running|done|failed`; `branch`; `open_pr` with `pr_title`, `pr_body`, `pr_draft`; `reason` (`rejected|permission|workflow|empty|error|pr`), `detail`, `head_sha`. At most one queued or running per task (`task_pushes_active_idx`).

Derived values (API, never stored):

- **unpushed** = kind `task` with an agent, `changes` non-empty, and `work_head <> pushed_work_head`.
- **PR state shown** ("PR open" in spec §11) = `pr_state`, separate from the runner's `state`.

## 3. Flows

### 3.1 Workspace git (runner, design §11)

1. When a task's agent container is first ready and before its first turn, the runner runs in that container (Kubernetes exec, as the agent user, no token anywhere in it), only if `/code/.git` does not exist: `git init -b shiplog`, `git add -A` (the repo's own `.gitignore` applies), one commit `shiplog base <commit>`, tag `shiplog-base`. Fixed identity `shiplog <shiplog@localhost>`, `--no-verify`. Idempotent (nothing when the tag exists). A `/code/.git` with commits but no `shiplog-base` (made by the agent) is an error, not skipped: the turn still runs, and the work report and any push fail and say why.
2. After every turn (done, failed or stopped) and before a push, the runner commits what is left (`git add -A`, commit `shiplog: work after message <id>` when anything is staged, `--no-verify`) and sends `WorkReport` (§5.3): `HEAD` and `git diff --numstat shiplog-base HEAD`, sorted, at most `MaxChanges`.
3. The agent's system note says: it may commit on the current branch; it must not push, rewrite `shiplog-base` or change remotes; shiplog pushes for the user.

The workspace's root commit is synthetic (the code arrives as GitHub's tar archive, without history). The push replays it onto the real base (3.2), so `export-ignore` files missing from the archive are never pushed as deletions.

### 3.2 Push (design §11, security §4)

1. A user asks (`POST …/pull-request` or `POST …/push`, §6). The API inserts a `task_pushes` row (`queued`), sets `tasks.branch` if empty, bumps the task's `generation`. The poll answer carries `Task.Push`.
2. The runner reports `running` (`PathPush`), commits leftovers and reports work (3.1.2).
3. **Bundle, no token:** exec in the agent container `git bundle create - HEAD refs/tags/shiplog-base`, streamed into the runner's cache (cap 500 MiB, like code archives). Served to the push Job only at `GET {code base}/bundle/<task>/<Derive(key, "bundle-<push id>")>`.
4. **Token:** `POST PathPushToken` → `PushToken` (§5.2). The API mints it with `Provider.PushToken` (contents write, this repo only, ≤ 1 hour). Never logged, never in an event, never on disk, never in the agent's pod.
5. **Clean throwaway Job** `push-<push id>` in the task's namespace: the tool image (toolchain, has git and curl), no code, no prepared archive, no code volume (new `runtime.Job.NoCode`), token only in the Job's Secret (`SecretEnv`), 256 MiB, 10 minutes. Its script, with `GIT_CONFIG_NOSYSTEM=1`, a fresh `HOME`, `GIT_TERMINAL_PROMPT=0` and no hooks:
   - fetch the bundle into a fresh repo; fetch `BaseCommit` (depth 1) from `Remote` with the token;
   - check that `shiplog-base` is the root of the bundle's `HEAD` (`git rev-list --max-parents=0`), else fail `error`;
   - replay the first-parent chain `shiplog-base..HEAD` onto `BaseCommit`: for each commit, apply its diff to the previous replayed tree (`git apply --cached --binary`), `git commit-tree` with the original author, committer, dates and message. The replay is deterministic, so a second push re-creates the same commits and is a fast-forward;
   - no change at all → exit as `empty`;
   - if `refs/heads/<Branch>` exists on the remote and is not an ancestor of the new head → `rejected` (never forced);
   - on the task's first push (`NewBranch`, no `pushed_sha` yet) an existing `refs/heads/<Branch>` → `rejected`, unless its tip is one of the replayed commits (an earlier push of this work whose report was lost); the API also refuses `Branch` = the task's `ref` (422), so the work never lands on the PR's base or on a branch shiplog did not make;
   - `git push <Remote> <new>:refs/heads/<Branch>` (no `+`, no `--force`); GitHub's "refusing to allow … workflow" → `workflow` with the file names;
   - always `DELETE RevokeURL` with the token when it ends.
6. The runner reports `done` with `Head` (remote) and `WorkHead` (local), or `failed` with a reason, deletes the Job, its Secret and the bundle.
7. The API on `done`: `pushed_sha`, `pushed_work_head`, push `done`. If `open_pr` and the task has no PR: `Provider.OpenPR` (base = the task's `ref`, head = `branch`, the stored title, body and draft); stores `pr_number`, `pr_url`, `pr_state = open`; queues the comment job (3.4). If opening fails the push row becomes `failed`, reason `pr`, with the error's sentence; asking again pushes (a no-op fast-forward) and opens the PR.

Pushing needs a GitHub App installation (`gitprovider.ErrNoApp` otherwise: a user's own token is never handed out). The App needs **Contents: write** and **Pull requests: write**; until the installation approves them, `PushToken`/`OpenPR` give `ErrPermission`, shown as "The shiplog GitHub App needs write access to Contents and Pull requests. An owner of the GitHub account must approve the new permissions in GitHub → Settings → Applications → shiplog."

### 3.3 PR previews (design §12)

- **Webhook** (`ghsync/webhook.go`): `pull_request` with action `opened`, `reopened`, `synchronize`, `closed`, `labeled`, `unlabeled`, `edited`, `ready_for_review` or `converted_to_draft`, for a repo some project holds, queues job `pr-preview-sync` (key `<repo>#<number>`, payload `{"installation_id","repo","number"}`) in the same transaction that records the delivery. Today's rules stay: verified, stored once by delivery id; merged PRs still queue the `Pulls` sync.
- **Sync job** (tasks): reads the PR with `GetPR` (never trusts event order) and, for each project of the installation's workspaces that holds the repo:
  - a kind `task` task with this `pr_number` or with `branch = HeadRef` (same repo, not closed): set `pr_number`, `pr_url`, `pr_state`. Closed or merged → `desired = deleted` (discarding; the record, chat and PR link stay; spec §6.3.8). This happens whether or not PR previews are on. Such a PR never gets a separate `pr` preview.
  - otherwise, with `projects.pr_previews` on: open and no label `no preview` or `no-preview` (case-insensitive) → ensure one kind `pr` task: title `PR #<n>: <title>` (cut to 200), `ref = pull/<n>`, `commit_sha` = head (fork: also `pr_approved_sha = ''`), `pr_*` fields, settings = built-in defaults plus the project default template with `agent = ''`. Existing task and a new head: same repo → `commit_sha = head`, bump generation; fork → only `pr_head_sha` (it waits for approval). Closed, merged, labelled, or previews turned off → `desired = deleted`.
  - queues the comment job when anything shown in the comment changed.
- **Forks** (`pr_fork`): claimed only when `pr_approved_sha = commit_sha`; every new head waits for `POST /api/tasks/{id}/approve-commit` by an owner or admin, which sets `commit_sha = pr_approved_sha = pr_head_sha` and bumps generation. The runner secrets route answers 409 for fork tasks, and `Task.Fork` tells the runner not to ask.
- **One-minute check** (installs without a public address get no webhooks): every `SHIPLOG_PR_CHECK_INTERVAL` the API lists open PRs (`ListOpenPRs` with the last ETag, kept in memory) of every repo of a project with PR previews on or with a task PR in `pr_state = open`, and queues `pr-preview-sync` for each PR whose head, labels or presence differs from the tasks table, and for each stored open PR missing from the list. Several API replicas are fine: queued jobs of one key coalesce.
- Turning PR previews off (`PUT …/pr-previews`) marks the project's kind `pr` tasks deleted.

### 3.4 The PR comment

Job `task-pr-comment` (key: task id, 5 attempts) calls `UpsertComment` with marker `<!-- shiplog-preview:<task id> -->` and stores the returned id in `pr_comment_id`. Body:

```
<!-- shiplog-preview:<task id> -->
**shiplog preview** for task #<number>: [Open preview](<SHIPLOG_PUBLIC_URL>/tasks/<task id>) · <state>
```

`<state>`: "starting", "live", "broken: <detail first line>", "waiting for approval of the new preview config", "waiting for an admin to approve commit <sha7>" (fork), "removed" (closed). When `SHIPLOG_PUBLIC_URL`'s host is `localhost`, `127.0.0.1` or `::1`, a second line: "This link works only on the computer that runs shiplog." Queued when: a PR is opened by shiplog; a kind `pr` task is created; a task with a PR changes `state` to `starting`, `ready`, `failed`, `needs_approval` or `closed`; a fork head waits for approval. Shiplog never merges, approves or closes a PR.

ponytail: no GitHub deployment status yet (design §12 names one); the comment carries the link. Add it with the Deployments permission when the PR page should show an environment.

## 4. `gitprovider` (Go, committed)

`gitprovider.Provider`: `PushToken`, `OpenPR` (idempotent per head and base), `GetPR`, `ListOpenPRs` (ETag, at most `MaxOpenPRs` newest first), `UpsertComment` (by id, then by marker, else create). Errors: `ErrNoApp`, `ErrPermission`, `ErrNotFound` (wrapped; test with `errors.Is`). `Factory func(ctx, workspaceID) (Provider, error)`; the GitHub factory keeps one provider per installation so cached PR tokens survive between calls.

GitHub implementation, package `ghprovider` (`backend/internal/gitprovider/ghprovider`):

- `func New(app *github.App, installationID int64, webURL string) gitprovider.Provider`
- `func NewFactory(app *github.App, installation func(ctx context.Context, workspaceID string) (int64, error), webURL string) gitprovider.Factory` — `ErrNoApp` when `app` is nil or the lookup returns 0.
- New `github.App.ScopedToken(ctx, installationID int64, repo string, perms map[string]string) (token string, expires time.Time, err error)`: `POST /app/installations/{id}/access_tokens` with `{"repositories":[<name>],"permissions":perms}`, never cached. Any 422 ("not granted" or the repo not in the installation) and 403 → `ErrPermission`, 404 → `ErrNotFound`. `github.App.BaseURL()` (exported) gives the API base for `RevokeURL` and the scoped client.
- `PushToken`: perms `{"contents":"write"}`; `Username "x-access-token"`, `Remote <webURL>/<repo>.git`, `RevokeURL <api base>/installation/token`. PR calls use a scoped token with `{"pull_requests":"write"}` (reads with `"read"`), cached in the provider until 5 minutes before expiry.
- `OpenPR`: `POST /repos/{repo}/pulls`; on 422 "already exists" returns the open PR from `GET /repos/{repo}/pulls?head=<owner>:<head>&base=<base>&state=open`. `State` is `merged` when `merged_at` is set. `Fork` = `head.repo.full_name` differs from the base repo (or head repo deleted). Labels lower-cased and sorted.
- `UpsertComment`: `PATCH /repos/{repo}/issues/comments/{id}`; on 404 search `GET /repos/{repo}/issues/{n}/comments` (at most 10 pages) for the marker, counting only comments whose author is a bot (`user.type = Bot`), so a person quoting the marker cannot have their comment taken over; else `POST`.

**Contract test** `gitprovidertest.Run(t *testing.T, newEnv func(t *testing.T) Env)` (new file in `gitprovidertest`), run against `Fake` and against `ghprovider` on an `httptest` fake of the GitHub endpoints above. `Env` gives the provider, a repo it may use, a way to add a PR (open, closed, merged, fork, labelled), to deny writes, to delete a comment (`DeleteComment(number, id)`) and to list a PR's comments (`Comments(number)`). It checks: push token non-empty, future expiry, HTTPS remote; denied → `ErrPermission`; `OpenPR` twice returns the same PR; `GetPR` states incl. merged and fork; unknown PR → `ErrNotFound`; `ListOpenPRs` lists only open ones and answers `notModified` for an unchanged ETag; `UpsertComment` creates once, edits by id, finds by marker after the id is gone, and never makes a second comment. The GitHub test also checks that the token request names only the one repo and the one permission.

## 5. Runner protocol (`runnerapi`, committed; `Major` stays "1")

Only additions; an older runner ignores them.

### 5.1 Poll

- `Task.Push *PushRequest` — the task's queued or running push (`ID`, `Status`, `Branch`, `BaseCommit` = `Task.Commit`, `NewBranch` = the task has no `pushed_sha` yet). A running push in the answer after a runner restart is run again from step 3.2.2.
- `Task.Fork bool` — fork PR preview: no `PathSecrets` call; every `${secrets.*}` and `prepare.secrets` value is empty; one info event "Fork PR: project secrets are not given to it."
- `Task.Kind` may be `KindPR`; `Task.Ref` is `pull/<n>`; when `Task.Commit` changes (generation bumps) the runner fetches the new archive and replaces `/code` in place, keeping the namespace, link and data, re-checks the config hash (new hash → `needs_approval` as today), re-runs `prepare` when the config has one, and restarts the services.

### 5.2 `POST PathPushToken` (`/api/runner/tasks/{id}/pushes/{push}/token`)

Empty body. 200 `PushToken` `{token, expires_at, username, remote, revoke_url}`. 404 unless the task is the runner's and the push is the task's; 409 (with the API's sentence) unless the push is `running` and the task desired running and not closed, or for `ErrNoApp`/`ErrPermission` (code `no_app` / `app_permissions`). The runner then reports `failed`, reason `permission` for those two codes, else `error`, with the sentence as detail.

### 5.3 `POST PathWork` (`/api/runner/tasks/{id}/work`)

`WorkReport {head, changes[{path, added, removed, binary}], truncated}`, checked with `ValidWorkReport` (400 otherwise). Only for kind `task` with an agent (else 404). Stores `work_head`, `changes`, `changes_truncated`. 204.

### 5.4 `POST PathPush` (`/api/runner/tasks/{id}/pushes/{push}`)

`PushReport {status, reason, detail, head, work_head}`, checked with `ValidPushReport`. `running` from `queued`; `done`/`failed` from `queued` or `running`; anything for an ended push is ignored (204). Detail is cut to 2000 characters and redacted by the runner. 204.

### 5.5 Runtime (runner piece, not shared)

`runtime.Job` gets `NoCode bool` (no code or prepared download, no code volume; runs in `/tmp`). NoCode Jobs get a fixed share outside the task's limits (`runtime.NoCodeMemoryMiB` = 256 MiB, 500m CPU, 4 GiB disk), added to the namespace quota as headroom like the prepare Job's. The runner reads the push result from the Job: on `Done`, `runtime.JobStatus.Message` carries the container's termination message (the runner has no `pods/log` RBAC), so the script writes its last line `shiplog-pushed <head> <work head>` to `/dev/termination-log`; failures fall back to the log tail. New `runtime.JobStatus.ExitCode` holds a failed Job's exit code: 10 `rejected`, 11 `empty`, 12 `workflow`, others `error`. New `runtime.Spec.CodeVersion` (set to `Task.Commit` for kind `pr`): when it differs from the stored one, `/code` is emptied and refilled and the pods restart (§5.1).

## 6. User API

All under today's middleware (session or MCP token, CSRF, workspace). Errors use `httputil` shapes: `{"error": sentence, "code"?: …, "fields"?: …}`.

Who may push, open a PR and delete: the task's creator, or an owner or admin (as for messages). Approve a fork commit and change PR previews: owners and admins (403 otherwise).

| Method and path | Body | Answer |
|---|---|---|
| `GET /api/tasks/{id}/pull-request/draft` | – | 200 `{"branch","base","title","body"}`. 409 `no_agent` for tasks without an agent. |
| `POST /api/tasks/{id}/pull-request` | `{"branch","title","body","draft"}` | 202 `Push`. 409 `pr_exists`, `push_active`, `nothing_to_push`, `task_closed`, `no_agent`, `no_app`; 422 fields `branch` (`ValidBranch`, or branch already fixed by a push and different, or used by another open task), `title` (1..256), `body` (≤ 65536 bytes). |
| `POST /api/tasks/{id}/push` | `{}` | 202 `Push` to `tasks.branch` (or the default branch name). 409 as above without `pr_exists`; `nothing_to_push` when not unpushed. |
| `GET /api/tasks/{id}/changes` | – | 200 `{"head","pushed_head","pushed_sha","changes":[FileChange],"truncated","unpushed"}`; `changes` is `[]`, never null. |
| `DELETE /api/tasks/{id}?discard=true` | – | as today; without `discard=true` an unpushed task answers 409 `unpushed` "This task has work that was never pushed. Push it, or delete it anyway." |
| `POST /api/tasks/{id}/approve-commit` | `{"sha"}` | 204. 409 `not_fork` (not a fork PR preview), `stale` (sha is not the PR's current head). |
| `GET /api/projects/{slug}/pr-previews` | – | 200 `{"enabled": bool, "can_edit": bool}` |
| `PUT /api/projects/{slug}/pr-previews` | `{"enabled": bool}` | 204 |

Defaults: branch `task/<number>-<slug>` where slug is the title lower-cased, runs of other characters as `-`, trimmed, at most 40 characters with a trailing `-` trimmed after the cut (`task/<number>` when empty); the dashboard's fallback uses the same rule; base = the task's `ref`; title = the task's title; body = the agent's last `message` event of its last done message (at most 60 000 bytes), then `\n\n---\nshiplog task #<number>: <SHIPLOG_PUBLIC_URL>/tasks/<id>`. ponytail: the agent's last reply stands in for a drafted description; ask the agent for one in a dedicated turn if replies prove a poor fit.

`Push` JSON: `{"id","status","branch","open_pr","reason","detail","head_sha","created_at","updated_at"}`; `id` is an int64 number, `reason` is `""` unless failed. `POST …/pull-request` after a `pr` failure is accepted with nothing unpushed (it needs only recorded changes), so the retry re-pushes as a no-op and opens the PR.

Added to task **Summary** (list rows): `"pr_number": number|null`, `"pr_url": string`, `"pr_state": string`.

Added to task **Detail**: `"branch": string`, `"pull_request": null | {"number","url","state","fork","head_sha","approved_sha"}`, `"push": null | Push` (the latest), `"unpushed": bool`, `"can_push": bool`, `"can_approve_commit": bool`. `kind` may be `"pr"`.

Compare (`GET /api/tasks/compare`) lists `tasks.changes` when `work_head` is set (`changes` = added plus removed lines, at least 1 so a binary file shows), falling back to the number of `file_changed` events for older tasks.

## 7. Env vars

| Name | Side | Default | Meaning |
|---|---|---|---|
| `SHIPLOG_PR_CHECK_INTERVAL` | API | `1m` | One-minute check of open PRs; `0` turns it off; otherwise at least `30s` (startup error below). |

Nothing new on the runner: the GitHub URLs come with the push token. `SHIPLOG_PUBLIC_URL` (existing) builds the comment link.

## 8. Screens (spec §10, design-language, 375 px, light and dark, loading/empty/error)

- **Task page header**: "Create PR" when `can_push`, the task has an agent, no PR and `unpushed`; disabled with the reason while a push is active. Opens a dialog: branch (editable until the first successful push), title, body (textarea, prefilled from the draft endpoint), "Open as draft"; submit → 202, then the push status line. With a PR: a chip "PR #34 · open/merged/closed" linking to GitHub, and "Push changes" when `unpushed`.
- **Push status line** under the header: queued/running "Pushing to `task/12-x`…"; failed with a sentence per reason — `rejected` "The branch changed on GitHub. shiplog never force-pushes; ask the agent to merge the remote changes.", `permission` the detail, `workflow` "GitHub refuses changes to workflow files from apps: <detail>", `empty` "Nothing to push yet.", `error`/`pr` the detail — and "Try again".
- **Changes tab**: rows path, `+added −removed` (or "binary"), "More files changed than listed here." when truncated (the API returns no count), "Not pushed" badge when `unpushed`; empty state "No changes yet."
- **Delete**: a 409 `unpushed` opens a confirm "Delete with unpushed work?" → `DELETE …?discard=true`.
- **Tasks list**: PR column (`#34` linked); kind `pr` rows show "PR #34" instead of an agent.
- **PR preview task page** (kind `pr`): no chat; header "PR #34 · <title>" linking to GitHub; fork waiting → banner "Fork PR: commit <sha7> waits for approval. Fork PRs get no project secrets." with "Approve commit" when `can_approve_commit`.
- **Project page → Preview** (where secrets live today): "PR previews" switch (owners and admins; read-only for others) with "Each PR opened on this project's repos gets its own preview. Label a PR "no preview" to skip it."

## 9. Tests that must exist (each piece, before ticking its boxes)

- runnerapi: validators (committed).
- gitprovider: the contract test on Fake and on GitHub (§4).
- API DB tests (`TEST_DATABASE_URL`): push request → poll carries it → token (Fake) → done → PR opened once, comment written once and edited in place; failed reasons stored; `pr` failure and retry; unpushed delete 409 and discard; work report stored and its bounds; runner cannot report on another runner's task or push; webhook queues `pr-preview-sync` in the delivery's transaction (redelivery queues nothing); sync job creates, updates (same repo), waits (fork), deletes on close and on the label, and closes a task's own PR state without a second preview; fork claim waits for approval and secrets answer 409; the one-minute check queues only changed PRs; another workspace's member gets 404 on every new route.
- Runner unit tests with the fake runtime: init and leftover commit scripts run in the agent container and never receive a token; the push Job spec has `NoCode`, the token only in `SecretEnv`, and the bundle URL with the derived secret; reports for done, rejected, empty, workflow; a restart re-runs a running push; KindPR commit change keeps the namespace and data.
- The push script itself, run against local bare repos with plain `git` (no network): replay onto a base with an extra `export-ignore`-style file, deterministic re-push is a fast-forward, a moved remote branch gives exit 10, no change gives 11, a hostile `.git/hooks/*` and `core.fsmonitor` in the workspace bundle are never run. Skipped when `git` is missing.
- Cluster (`//go:build cluster`, must compile): a hostile git hook in the workspace cannot read the token (security §4 "Proved by"); a push Job pushes to a local git server in the cluster.
- Frontend: unit tests for the reason sentences and the default branch slug, typecheck, lint.

## 10. Not in milestone 5

"Open as task" on a PR made elsewhere (spec §6.5); "When finished: open a draft PR" (automatic draft PRs); the patch download on delete (spec §12); GitHub deployment statuses; a `.shiplog/` change in a PR keeps today's per-hash approval instead of "the base branch's version until approved"; "N commits behind" and **Update**; GitLab.
