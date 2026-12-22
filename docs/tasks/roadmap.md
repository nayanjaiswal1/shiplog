# Tasks: roadmap

Status: draft. Riskiest first. Each milestone works end to end, is a few small PRs, and is checked against a real cluster. The work can stop after any of them and still leave something useful.

No dates: milestone 1 is there to find out how hard the rest is.

## Where we are (2026-12-21)

**Done:** the plan, and the network-blocking test on the ideapad ([results](../../openspec/changes/run-project-preview/design.md#measured-network-blocking-on-k3s-2026-12-21)). No product code exists yet.

**Next, in order** ([task list](../../openspec/changes/run-project-preview/tasks.md)):

1. ~~Prove that a waiting first container closes the half-second gap (0.2b).~~ Done 2026-12-22: it works.
2. Run MindForge by hand in a temporary `shiplog-test` namespace, at most 4 GB; measure memory and start time; delete the namespace (0.3 to 0.5).
3. Extend the first feature's spec and task list with its dashboard part: first tables, API, runner connection, three simple screens. They still describe a command-line version only.
4. Build milestone 1.

**Owner decisions still open:**

- Make `kit` public, with its history, under Apache-2.0? Until then, step 2 needs a read-only GitHub token on the ideapad.
- Licence for shiplog, and a fresh public history or the existing one ([open-source.md](../open-source.md#decisions-for-the-owner)).

**Agreed on 2026-12-22:** AI keys stay encrypted in shiplog and in the runner's memory. The agent gets only a pass for its own task and provider, through the gateway. Keys can be paused, limited, replaced and deleted, with effect on the next request. Subscription logins are allowed but warned about, and an admin can turn them off. Details: [security.md](security.md#5-model-credentials).

**Limits agreed so far:** nothing goes public without the owner's yes; existing apps on the ideapad are not changed; the laptop's `docker` command points to a small remote server, so do not create previews there.

### Status of milestone 1b, data and MindForge (2026-12-22)

**Built:** the contract ([m1b/contracts.md](../../openspec/changes/m1b/contracts.md)), migration `011_project_secrets.sql`, and the shared types: runner API secrets route and task fields, config types, runtime Jobs, data names, keys and interfaces. The contract now keeps prepare secrets and shared caches to the base branch, retries failed Jobs, keeps templates while they are built, rebuilds prepare per commit without `watch`, keeps the MinIO secret within 40 characters and scans uploads after decompression. Unit tests cover the keys and these rules.

**Not built yet:** config parsing of the new keys, the project secrets API and page, the Kubernetes Jobs, the Postgres and MinIO code, `deploy/data`, the runner steps and the dashboard parts ([task list](../../openspec/changes/m1b/tasks.md)).

**Unverified:** nothing has run on a cluster; cluster tests and the MindForge checks (1a tasks 0.3 and 5.x, 1b section 7) need the owner's cluster.

**Open decisions (owner):**

- Make kit public, or keep the `KIT_READ_TOKEN` project secret for MindForge's prepare. Prepare secrets now reach only previews of the base branch, so previews of other MindForge branches cannot install a private kit until it is public. The licence choice stays with the owner.
- Which Postgres major version the shared data server runs: MindForge compose uses 16, its dv preview uses 17. The contract assumes 16, and tasks must match the server's major version.
- MinIO image source and licence: upstream stopped publishing community images and binaries in 2025. Pick a pinned release tag or registry, or another S3 server (e.g. Garage or SeaweedFS), before installing `deploy/data`.
- Publishing the toolchain image to ghcr (through CI on main), and whether the runner's default is the mutable `:main` tag or a pinned `sha-` tag.
- Whether MindForge's `migrate` works with only `DATABASE_URL`/`PG*` set (the template Job gives it nothing else). If not, the config needs a `data.postgres.env` key, which is a contract change.
- Public browser links to MinIO files for previews (not in 1b). MinIO is reachable only inside the cluster.
- Running it on a real cluster: installing `deploy/data` and the runner with its data Secret, plus the MindForge checks. Owner only; nothing here touched a cluster, docker or GitHub.
- Security trade-offs to confirm: the runner holds the shared Postgres superuser login; project-secret and database values sit as env values in task Deployment specs (readable only by the runner's role); the upload scan sees raw bytes inside the tar, not nested archives or encoded forms.

## Order

**The dashboard comes first.** From milestone 1 on, everything is started and seen in the dashboard. Each milestone adds to the same screens, so there is always something real to use.

| # | In the dashboard you can | Depends on |
|---|---|---|
| 1 | Press Start on a project, open its live preview, delete it | – |
| 2 | Write a prompt, watch Claude work, see the preview change | 1 |
| 3 | Run several tasks at once, with shared or separate data | 1 |
| 4 | Use templates, all settings, compare, limits for each person and team | 2, 3 |
| 5 | Open a PR and see its preview link | 4 |
| 6 | Start fast, sleep, and use Codex | 4 |
| 7 | Install it on one computer with one command | 6 |
| 8 | Install it from GitHub as a stranger | 5, 7 |

## 1. A preview from a config file

Full detail: [run-project-preview](../../openspec/changes/run-project-preview/proposal.md).

- **Builds:** config reader, Kubernetes runtime, the runner's limited rights, data, proxy, record and cleanup; the first tables and API, the runner connection, and three simple screens: task list, start a preview, task page with preview, logs and delete
- **Proves:** MindForge starts and can be used; two run at once; delete leaves nothing; private addresses blocked; the runner cannot touch other namespaces
- **Measures:** first and later start times; memory for one and two previews
- **Stop and think if:** network rules or the runner's limited rights do not work on k3s, or one MindForge preview needs more than about 5 GB

## 2. Claude edits, the preview updates

- **Builds:** agent container, Claude adapter, common events, model gateway with a pass for each task (real key never in the container), pause and delete of keys, prompt box and live chat on the task page, continue a session
- **Proves:** an edit is visible without a restart; a follow-up message remembers the first; no key or token can be read inside; **Stop** and **Pause** cut off a running request at once
- **Decides:** whether one process for each message feels fast enough

## 3. Separate data, by rule

- **Builds:** shared-or-new rules with reasons, template databases, UI-only tasks and shared backend, switch to full stack, limits, repair loop
- **Proves:** three tasks cannot read each other's data; killing the runner at every step still ends clean; a UI-only task that edits backend code gets its own backend first

## 4. Complete dashboard

- **Builds:** limits and fair turns, several runners, all remaining screens from [spec.md](spec.md#10-screens), templates and settings merge, live events
- **Proves:** a task from prompt to delete without a terminal; every state shown correctly; 375px, light and dark; one user cannot see another workspace's tasks; two people with different projects work at once; a second runner takes tasks
- **Order inside:** new task with all settings → templates → limits → compare
- **Design:** screens reviewed with the `ui-design` skill before they are built

## 5. GitHub

- **Builds:** new App permissions and the approval message, bundle and push, PR creation, one comment, webhooks and one-minute check, fork approval
- **Proves:** open, push, close and fork on a test repo; a hostile git hook cannot get the token; nothing is ever force-pushed

## 6. Fast start and Codex

- **Builds:** project images, building a project's own Dockerfile, waiting workspaces, sleep and wake, Codex adapter, switching agents
- **Proves:** speed goals in [spec.md](spec.md#15-version-1-is-done-when) met, or corrected with a reason; Codex passes the same contract test as Claude
- **Note:** if milestone 1 shows slow starts, project images move earlier

## 7. One-command install

- **Idea to prove:** run a small k3s inside Docker, as the k3d tool does. People without a cluster then use the same Kubernetes version, and no second runtime has to be built or maintained.
- **Builds:** Docker Compose file with web, API, Postgres and k3s with the runner; first-run checks
- **Proves:** the same journey on Linux and on Docker Desktop for Windows and macOS; network blocking works there too
- **Cost:** the k3s container needs elevated rights on that computer and some memory of its own, to be measured
- **If it fails:** build the separate Docker runtime described in [design.md](design.md#kubernetes-first-docker-second)

## 8. Public release

- **Builds:** one-command install, first-run checks, "draft it for me", sample project, docs
- **Proves:** someone who did not build it installs it from the README; shiplog, FMS and two unrelated open-source projects also run from a config file; [open-source checklist](../open-source.md) complete

## How AI builds it

1. **Spec first.** Each feature gets a folder in `openspec/changes/`: why, requirements with scenarios, design, tasks. The owner approves it before code.
2. **Checks before code.** Each scenario becomes a test or a written manual check. "Done" means it was run and the output was seen.
3. **Small PRs.** One numbered group of tasks for each PR; it must be reviewable in one sitting.
4. **A fresh reviewer.** A new AI session, without the builder's conversation, reviews each PR against the spec.
5. **A person reviews** anything that touches credentials, push, delete, approval or network rules.
6. **One coding agent at a time** until milestone 3. The interfaces still move, and parallel work would conflict.
7. **When the spec is wrong**, change the spec in the same PR and say why. Do not quietly build something else.
8. **After a milestone**, move the finished requirements to `openspec/specs/` and write the measured numbers into these documents.

Skills already in use cover the rest: `ai-bug-guard` before and after a change, `ai-code-testing-framework` for tests, `ui-design` for screens. No other process framework is added on top.

From milestone 5, shiplog builds shiplog: its own tasks run as tasks.
