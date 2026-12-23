# Tasks: security

Status: draft. How it is built: [design.md](design.md).

## 1. In one paragraph

An AI agent runs commands that nobody checked first, on code that may contain hidden instructions. So the agent is treated as **untrusted**: it works in a container that holds nothing worth stealing except the task's own code and test data. Containers share the machine's kernel, so this protects against mistakes and ordinary misuse, **not** against a skilled attacker with a kernel exploit. Version 1 is for people and teams who trust each other. A public service for strangers needs the stronger isolation in [design.md](design.md#163-between-workspaces).

## 2. What we protect

1. The host machine and other programs on it
2. GitHub tokens and what they can change
3. Model keys and logins
4. Other tasks' code and data
5. Shiplog's own database and sessions
6. Any production system

## 3. Who might cause harm

| Source | Example |
|---|---|
| The agent, by mistake | Deletes files, drops a database, starts something that eats all memory |
| Hidden instructions | A web page, issue or package tells the agent to send secrets away |
| A bad package | An install script looks for tokens |
| A stranger's fork PR | Code written to escape or steal |
| A preview's visitor | Finds a public preview link |
| A page inside a preview | Tries to act on the dashboard with your session |

## 4. Threats and answers

| Threat | Answer | Proved by |
|---|---|---|
| Escape to the host | Non-root, no capabilities, no new privileges, default seccomp, no Docker socket, no Kubernetes token, no host folders | Test lists the container's settings |
| The runner damages other apps in the cluster | A narrow role, plus an admission policy that limits it to its own namespaces | Test tries to change another namespace |
| Reaching the local network, other apps or cloud metadata | Outgoing rules; the preview does not start without them | Test connects from inside |
| Stealing a GitHub token | It is never in a task container. Work leaves as a git bundle made without a token; a clean throwaway Job with no code and no code volume pushes it. The push token is only in that Job's Secret, never logged, in an event or on disk. | Runner test: the push Job has no code and the token only in its Secret. Cluster test searches environment, files and process list |
| Tricking git into running a program with the token | The token is never used with the agent's `.git` folder. The push Job fetches the bundle into a fresh repo, with no hooks, `GIT_CONFIG_NOSYSTEM=1` and a fresh `HOME`. | Push script test with a hostile hook and `core.fsmonitor`; cluster test with a hostile hook |
| A forged history in the bundle | The bundle's root must be `shiplog-base`. Only its first-parent commits are replayed, as diffs, onto the base commit fetched from GitHub. | Push script test |
| Someone else fetches the bundle | Served only at a URL with a secret derived for that push; deleted when the push ends | Runner test |
| Pushing to another branch or repo | Token for one repo, Contents write only, at most one hour, revoked at the end. Branch name checked, and never the PR's base branch; a task's first push only creates a branch (an existing one is refused), so later pushes only fast-forward a branch shiplog made; no force: a branch that moved on GitHub is rejected. Branch protection on GitHub is still advised, because GitHub tokens cannot be limited to one branch. | gitprovider test: the token request names one repo and one permission. Push script test: a moved branch is rejected, and a first push to an existing branch (the base included) is refused. DB test: the base branch is refused with a 422 |
| Changing CI to steal repo secrets | No permission to change workflow files | GitHub refuses it; the push fails and names the files |
| Stealing a model key | The key stays in the runner's gateway, which adds it to requests | Test, as above |
| Misusing the gateway | Each task has its own gateway password, valid while it runs, for the model address only, with a request limit | Test |
| Reading other tasks' data | Own login, database, bucket, Redis, network | Test uses one task's login on another |
| Filling memory, CPU, processes, disk | Limits; tasks wait when there is no room | Test |
| Changed config runs new commands | Approval tied to the file's hash | Test |
| Fork PR | An owner or admin approves each new commit; no project secrets (the runner's secrets route answers 409); separate cache (`pull/<n>` never shares the base branch's prepared result) | DB test: the claim waits for approval and secrets answer 409 |
| Poisoned cache reaches other tasks | Project images are built only from the approved base branch. A task's writes to the cache stay in that task. | Test |
| Preview page attacks the dashboard | Other host name, shiplog cookies removed, existing CSRF check on every change | Test |
| Public preview found | Sign-in in front; random letters in the name | Test |
| Secrets in logs or chat | Known values replaced before storing. A changed form, such as base64, can still get through. | Unit test |
| Deleting something that is not ours | Needs both a record and a mark; otherwise only shown | Test |
| Connecting to production by mistake | The user confirms external servers; seeds are made-up; docs say so. Shiplog cannot detect production reliably. | – |

**What stays possible:** the agent has internet access, so it can send out the code and test data it works on. An optional allow-list of addresses comes after version 1. Do not put real customer data in seeds.

## 5. Model credentials

| Kind | Where it lives | Can the agent read it? |
|---|---|---|
| **API key** (recommended) | Encrypted in shiplog; in memory in the runner | No |
| **CLI login** with your own Claude or Codex subscription | A volume for that user on the runner | **Yes**, because the CLI itself must read it. The screen says so before you connect. |

The API also decrypts an API key, in memory only, for two calls of its own: checking a key when it is added or replaced, and "Draft it for me" ([config](config.md#draft-it-for-me)), which sends the repo's quoted files to the key's provider. The key is never logged, stored elsewhere or put in an error, and these calls never run code from the repo.

### 5.1 How an API key reaches the agent, without the agent holding it

```
you ──► dashboard ──► API: key stored encrypted ──► runner's gateway: key in memory only
                                                         ▲
agent container: ANTHROPIC_BASE_URL = gateway ───────────┤
                 ANTHROPIC_API_KEY  = task pass, not the key
                 OPENAI_BASE_URL    = gateway/v1 ────────┘
                 CODEX_API_KEY      = task pass, not the key
```

Claude Code sends the pass in `x-api-key`; Codex sends it as `Authorization: Bearer <pass>`. The gateway reads the pass only in the header and after the prefix of the provider it was issued for, and forwards the real key the same way (`Bearer <key>` for OpenAI). A Claude pass is refused on OpenAI's path `/v1/responses`, and a Codex pass on Anthropic's paths. Of the agent's request headers only `Content-Type`, `Accept` and the provider's own list go on (Anthropic: `Anthropic-Version`, `Anthropic-Beta`; OpenAI: `OpenAI-Beta`, `originator`, `session_id`); cookies, other authorization headers and `ChatGPT-Account-Id` are dropped. Tokens are counted from Anthropic's and OpenAI's answers, streamed or not.

1. You paste the key once, in Settings → Coding agents, for yourself or for the whole workspace. It is stored encrypted and never shown again; the screen shows only its last 4 characters.
2. When a task starts, the runner creates a **task pass**: random, valid only for that task, only for that agent's provider, only while the task runs.
3. The agent container gets the gateway address and the task pass, through the CLI's normal setting for another API address. The real key never enters the container (**check**, milestones 2 and 6: both CLIs accept another address).
4. Each request goes through the gateway. It checks the pass, the provider and the limits, swaps the pass for the real key and sends the request on. It sends nothing to any other address.
5. The gateway counts requests and tokens for each task, which gives cost tracking later.

### 5.2 Controls

| You want to | Do | What happens |
|---|---|---|
| Stop one task's AI use now | **Stop** on the task | Its pass is cancelled at once. Even a running request gets refused. Files are kept. |
| Let a task use only one agent | Nothing: always so | A Claude task's pass cannot call OpenAI, and the reverse |
| Pause a key without deleting it | **Pause** on the key | All passes using it are refused. Tasks show "Needs you: key paused". **Resume** continues. |
| Delete a key | **Delete** on the key | Removed from the database and from the runner's memory. Tasks using it show "Needs you", and you choose another key or agent. |
| Replace a key | **Replace** | Running tasks keep working: they hold a pass, not the key |
| Limit spending | Limits on the key | Most tokens a task may use, most a day, models allowed, requests a minute. At a limit the task shows "Needs you" with the reason. |
| See who used it | Key's **Usage** | Each task, person, agent, model and token count |
| Keep a key for some projects only | Projects on the key | Other projects cannot use it |

Workspace keys are managed by admins and owners. A member manages only their own keys.

The same pattern is used for every other secret: GitHub tokens are short and limited to one repo, project secrets go only to the services that name them, and deleting any secret takes effect on the next request, without restarting the runner.

### 5.3 CLI login with a subscription

The gateway cannot stand in for this login, because the CLI must read it itself. So:

- It is given only to that person's own tasks, only to that agent's container, and only while the task runs.
- **Delete** in shiplog removes the stored copy and stops the tasks that use it.
- Because the agent could have read it, deleting it in shiplog is not enough after a suspected leak. Sign out of it at the provider as well; the screen links there.
- For this reason API keys are recommended, and a workspace admin can turn CLI logins off.

Rules for the CLI login:

- Only the official, unmodified CLI, started for the person who signed in.
- The sign-in happens in the CLI's own flow. Shiplog never shows a "Sign in with Claude" button, never uses the login for its own calls, and never shares it between users.
- Only that agent's login file is given to the container, never the home folder.
- Providers' terms on this can change. They are checked again before the public release, and the feature can be switched off without affecting API keys.

## 6. Secrets by lifetime

| Secret | Created | Removed |
|---|---|---|
| Clone token | by the API for each fetch into the runner's bare repo cache: one repo, Contents read; in the runner's memory only, given to git through its environment (never argv, a file, a log or a task container) | expires within an hour; dropped after the fetch |
| Push token | by the API for each push: one repo, Contents write, at most one hour; only in the push Job's Secret | revoked when the push ends; the Job and its Secret are deleted |
| PR token | by the API for PR calls: one repo, Pull requests only; kept in the API's memory | unused 5 minutes before it expires |
| Workspace bundle | for each push, in the runner's cache (no token in it) | deleted when the push ends |
| Private package token | entered by an admin | used only during `prepare`, never in an image layer |
| Project secrets | entered by an admin | until removed; given only to services that name them |
| Task database, bucket and random values | with the task (never in a waiting workspace: added when a task takes it) | with the task |
| Runner token | when a runner is added | when it is removed; only a hash is stored |

## 7. Installs

- By default everything listens on `127.0.0.1` only.
- Opening it to a network needs HTTPS, sign-in and a preview domain. The runner refuses a public preview address without sign-in.
- **Kubernetes:** the runner can create and delete namespaces that carry its name. A separate cluster is safer than one that also runs production apps.
- **Docker:** the runner has root-level power over its machine. Use a separate machine or virtual machine if others can create tasks.

## 8. Before the public release

- [ ] Every "Proved by" test runs in CI
- [ ] A review by a person of push, gateway, delete and approval code
- [ ] `SECURITY.md` with a private way to report problems
- [ ] The limits of containers stated in the README, not only here
