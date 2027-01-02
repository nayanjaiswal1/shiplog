# Tasks: product spec

Status: draft, waiting for approval.

| Document | Answers |
|---|---|
| This file | What the product does and how it behaves |
| [design.md](design.md) | How it is built: parts, tables, API, containers, data, cleanup |
| [config.md](config.md) | The `.shiplog/preview.yml` file, with a full MindForge example |
| [security.md](security.md) | What we protect, from whom, and what we do not |
| [roadmap.md](roadmap.md) | Milestones, how each is proved, how AI builds it |
| [../open-source.md](../open-source.md) | What must be done before the repo goes public |
| [run-project-preview](../../openspec/changes/run-project-preview/proposal.md) | The first feature, ready for approval |

## 1. What it is

Write a task, choose an AI coding agent, watch the change live in its own preview, ask for edits, open a PR. Everything the task created is cleaned up afterwards.

It joins what shiplog already does, so one product covers the whole path:

**task → AI builds it → live preview → test → PR → release notes**

## 2. The problem

- There are many ideas and several projects. Working on one blocks the others: one checkout, one database, one set of ports.
- Seeing an AI's change means pulling a branch, running migrations, starting servers and reading code.
- Agents running in parallel overwrite each other's data and fight over ports.
- Preview hosts such as Vercel and Render show a branch after it is pushed. They do not run the agent, and the database copy is left to you or to a paid plan.

## 3. Who it is for

Teams, and single developers, with existing full-stack projects (web app, API, database), who want several ideas in progress at once and want to judge the result by using it. One install serves **many users, many workspaces, many projects and many machines**.

Not for: people who want an app generated from nothing in a hosted builder, or, until stronger isolation is built, a public service where strangers share machines (section 13.2).

## 4. What already exists

From reading their docs and some source on 2026-12-21. None of them were run.

| Tool | Close because | Missing for us |
|---|---|---|
| Agor | Many agents, one board, separate environments | Licence (BSL 1.1) bars competing commercial use |
| sandboxd | Sandboxes for agents, MIT | No Compose, no managed databases, no PR creation |
| ProPR | Issue to PR | Previews depend on services such as Vercel |
| Tekton | A database mode for each preview | Needs NixOS |
| Vibe Kanban | Board of parallel agents | The company behind it shut down |
| container-use | One container per agent | Archived |
| Coolify, Dokploy | PR previews on your own server | No coding agents |

**The gap:** any supported agent, your own cluster or plain Docker, a full-stack preview, and separate data for each task, in one tool. Running agents in parallel is not enough by itself.

## 5. Words used

| Word | Meaning |
|---|---|
| **Project** | Existing shiplog project, with one or more GitHub repos. A task works on one repo in version 1. |
| **Task** | One piece of work: prompt, settings, branch, chat, preview |
| **Coding agent** | Claude Code or Codex, running in the task's container. Not shiplog's existing *browser agent*, which tests a web page. |
| **Preview** | The running copy of the app for a task or PR |
| **Preview config** | `.shiplog/preview.yml`: how to run the project |
| **Template** | Saved task settings |
| **Runner** | The program that starts and removes containers, on your Kubernetes cluster or Docker machine |
| **Shared backend** | One running copy of the base branch's backend, used by UI-only tasks |

## 6. User journey

### 6.1 First time

1. **Install** on a Kubernetes cluster (k3s is enough), or with one Docker Compose command on a single machine.
2. **Sign in** with GitHub and install the GitHub App on the repos you choose.
3. **Connect an agent**: paste an API key, or sign in to the official Claude Code or Codex CLI (see [security.md](security.md#5-model-credentials)).
4. **Check** page: cluster or Docker reachable, network blocking works, memory available, GitHub connected, agent connected. Each failure says how to fix it.

### 6.2 Add a project

1. Pick the project. If the repo has `.shiplog/preview.yml`, go to step 3.
2. "Draft it for me" runs an agent that reads the repo and proposes the file. You see it as a diff.
3. Shiplog shows in plain words what will run: services, ports, data, install commands, secrets needed.
4. You enter the missing secrets and approve. **Nothing from the repo runs before this approval.**
5. A test preview of the base branch starts. If it works, the project is ready and its image is kept for fast starts.

### 6.3 Do a task

1. Press **New task**, write the prompt, pick a template or keep the default.
2. The panel below shows the final settings, what will be shared, what will be new, and why. Change anything.
3. **Start.** The agent begins; the preview starts alongside.
4. Watch the chat and the preview side by side. Send another message at any time; it is delivered when the agent finishes its current step, or press **Stop** first.
5. When the agent finishes, the checks run and the task becomes **Ready**, with the changed files listed.
6. Ask for changes, hand it to another agent, or press **Create PR**.
7. The PR gets the preview link. A push updates the same link.
8. When the PR is merged or closed, the task's containers and data are removed. The task record, chat and PR link stay.

### 6.4 Try several ideas

- **Duplicate** a task with the same prompt and a different agent, model or rule.
- "Try two agents" creates one task for each agent.
- **Compare** shows two previews side by side with their changed files, check results and time taken.
- **Keep this one** opens the PR and offers to delete the others. It never deletes them without asking.

### 6.5 PRs made elsewhere

- A PR opened by a person or another tool gets a preview automatically, if the project has this turned on.
- **Open as task** lets you ask an agent for edits on that PR's branch.
- PRs from forks wait for approval.

## 7. Task settings

Everything can be set **before** the task starts.

| Setting | Choices | Built-in default | Can change later? |
|---|---|---|---|
| Prompt | free text, images | empty | by sending a message |
| Text before / after the prompt | free text, from the template | empty | no |
| Agent | Claude, Codex | the one you connected | yes, from the next message |
| Model, effort | what that agent offers | the agent's own default | yes, from the next message |
| Type | UI only, backend only, full stack | full stack | yes; UI only → full stack also happens automatically |
| Base branch | any branch | repo's default branch | no; duplicate the task |
| Branch name | free text | `task/<number>-<short-title>` | before the PR |
| Rules | extra instructions | none; the repo's own `CLAUDE.md` / `AGENTS.md` always apply | yes, from the next message |
| Data, per service | automatic, shared, new container | automatic | no; duplicate the task |
| Starting data | empty, seed, template | template if ready, else seed | "Reset data" button |
| Extra environment values | name and value | none | yes; restarts the service |
| Checks | commands from the preview config; can be switched off one by one | all on | yes |
| Limits | memory, CPU, run time, idle time | from the instance | yes, up to the ceiling |
| When finished | wait for me, open a draft PR | wait for me | yes |

What each **type** starts:

| Type | Agent | Frontend | Backend | Data |
|---|---|---|---|---|
| UI only | yes | own | shared, base branch | shared with other UI-only tasks |
| Backend only | yes | base branch, own container, not the focus | own | own |
| Full stack | yes | own | own | own |

UI-only tasks share the shared backend's data. What one of them saves, the others can see. The settings panel says this.

## 8. Templates

A template is a saved set of the settings above. A field left empty means "no opinion".

**Order.** The later one wins:

1. Built-in defaults
2. Project default template
3. Template chosen for this task
4. What you change on the task

Two exceptions: **rules are added together**, not replaced, and **limits can never exceed the instance ceiling**.

Example:

| Setting | Built-in | Project default | Chosen "UI change" | You | Final |
|---|---|---|---|---|---|
| Agent | first connected | Claude | – | Codex | **Codex** (you) |
| Type | full stack | – | UI only | – | **UI only** ("UI change") |
| Rules | – | "Use existing components" | "Check at 375px" | – | **both** |
| Memory | 4 GB | – | 8 GB | – | **6 GB** (instance ceiling) |

Templates that come with the product:

| Template | Sets |
|---|---|
| UI change | UI only; "reuse existing components, check mobile and dark mode" |
| Bug fix | full stack; "write a failing test first, then fix the cause" |
| New feature | full stack; "propose a short plan and wait before writing code" |
| Backend change | backend only; "add tests for changed behaviour" |
| Try two agents | one prompt, one task for each connected agent |

- A template belongs to a workspace or to one project. Admins and owners edit workspace templates; any member can edit their own project-level ones.
- One default per project.
- The final settings are saved with the task. Editing a template never changes a task that already exists.
- Secrets cannot be stored in a template.
- The API and MCP accept the same settings, so another AI can create a task.

## 9. Shared or new data

Fixed rules decide, not AI, so the same project always gets the same answer. Each choice shows its reason and can be overridden.

| Service | Normally | New container when |
|---|---|---|
| Postgres | shared server; new database and login | different major version; an extension the shared server lacks; custom server settings |
| MinIO | shared server; new bucket and login | you ask for one |
| Redis | **new small container** | always, unless the preview config names the setting for a key prefix; then shared |

What the user sees:

```
Postgres   new database on the shared server     version 17 and all 5 extensions available
Redis      new container                         this project has no key prefix setting
MinIO      new bucket on the shared server       default
Backend    shared (base branch)                  task type is UI only
```

- **Your own servers.** You can point a project at an existing development Postgres, Redis or MinIO. Shiplog needs a login that may create databases or buckets. It creates new ones and never touches what is already there. You must confirm that it is not production.
- **UI only that grows.** If the agent changes a file outside the project's UI folders, the task becomes full stack **before** that code runs. Its own data is created and the chat says so. If memory is short, it asks first.
- **Reset data** recreates the task's own database, bucket and Redis from the starting data, after a confirmation.

## 10. Screens

Follows [../design-language.md](../design-language.md): dense rows, status dots, few colours. Every screen has loading, empty and error states and works at 375px, in light and dark.

### 10.1 Tasks (`/tasks`)

- One row for each task: status dot, title, project, agent, type, preview link, PR number, last activity.
- Filters: project, status, agent. Paged.
- Top right: **New task**. Below the title: running previews and memory in use, against the limit.
- Row actions: open preview, stop, delete.
- Empty: "No tasks yet. Describe a change and an agent will build it." with **New task**.
- No runner connected: a banner with the command to start one.

### 10.2 New task (`/tasks/new`)

- Prompt box first and focused. Project and template above it.
- "Settings" shows one line per setting with its source; opening it allows changes.
- "What will be created" lists shared and new services with reasons.
- **Start** is disabled only with a stated reason, such as "No Claude login. Add one."

### 10.3 Task (`/tasks/{id}`)

- Left: chat, with agent steps folded ("Edited 3 files", "Ran tests: passed").
- Right, as tabs: **Preview**, **Changes**, **Logs**, **Details**.
- Preview: the live page, address, open in new tab, phone/desktop width, reload, restart.
- Changes: files with added and removed lines.
- Logs: one per service, plus preparation. Errors are marked. "Ask the agent to fix this" sends the last lines.
- Details: final settings with sources, services with reasons, limits and use, everything that delete will remove.
- Header: status, agent, Stop, Create PR, more (duplicate, reset data, delete).
- Phone: Chat and the tabs become one row of tabs.

### 10.4 Compare (`/tasks/compare?a=&b=`)

Two previews side by side, or one at a time on a phone, with changed files, checks and time below.

### 10.5 Settings

- **Templates**: list, edit, set the project default.
- **Coding agents**: your keys and the workspace's keys, each with its name, last 4 characters, status (working, paused, failing), limits, allowed projects and usage. Actions: add, pause, resume, replace, delete. A saved key is never shown again. Subscription logins are listed separately, with a warning and a link to sign out at the provider. How keys are protected: [security.md](security.md#5-model-credentials).
- **Runners**: connected machine, version, memory, running previews, instance limits.
- **Project → Preview**: config, approval state, secrets, shared backend, project image and its age, PR previews on or off.

## 11. States

| Task | Means | What you can do |
|---|---|---|
| Queued | waiting for a runner or for room | cancel, see position and reason |
| Preparing | workspace and data being created | cancel, watch the steps |
| Working | agent is running | message, stop |
| Needs you | agent asked a question or needs approval | answer |
| Ready | agent finished; checks shown | message, create PR, delete |
| Asleep | no visit for the idle time (default 30 minutes); containers stopped, files and data kept. "Waking up" while it starts again | open the preview or send a message (both wake it), delete; after 14 days asleep you are asked to delete or keep it |
| Failed | could not prepare, or the agent stopped with an error | see the reason, retry, delete |
| Stopped | you stopped it, or a limit was reached | continue, delete |
| PR open | PR exists | message, delete |
| Closed | merged, closed or deleted; resources removed | view, duplicate |

| Preview | Means |
|---|---|
| None | not started yet |
| Starting | services starting; the page shows which one |
| Live | public service answers |
| Broken | a service stopped or never became ready; logs shown |
| Asleep | containers stopped after no visits; opening the link shows "Waking up" and wakes it in about 30 seconds |

The two are separate. A broken preview does not stop the agent, and a failed check does not hide the preview.

## 12. When things go wrong

| Case | What happens |
|---|---|
| Not enough memory | Sleeping previews free it first. Then the task waits, with the reason. A running task is never killed to make room. |
| Agent login expired or out of quota | Task becomes "Needs you", with the provider's message. Continue after fixing it, or switch agent. |
| Key paused, deleted or at its limit | Task becomes "Needs you" and names the key and the reason. Resume the key, raise the limit, choose another key or switch agent. Files are kept. |
| Agent runs too long | Stopped at the time limit. Work is kept; "Continue" gives more time. |
| Install command fails | Task fails at "Preparing" with the last log lines. The agent can start without a preview if you choose so. |
| Migration breaks the task's database | "Reset data". Other tasks are not affected. |
| Base branch moves on | Shown as "12 commits behind". **Update** asks the agent to merge it and solve conflicts. |
| Push rejected | The branch changed on GitHub. Shiplog never force-pushes; it offers to merge the remote changes. |
| PR changes workflow files | GitHub refuses it without an extra permission. The message says so and names the files. |
| Runner restarts | Previews come back. An agent that was working continues its session, or the task shows "Stopped" with **Continue**. |
| Runner offline | Tasks show "Runner offline since 14:02". Nothing is marked as deleted until it really is. |
| Delete with unpushed work | Asks, and offers to download the changes as a patch. |
| Disk nearly full | New tasks wait. Old project images are removed first, never task data. |

## 13. Who may do what

Uses the workspace roles that exist today. Project visibility still follows GitHub read access.

| Action | Member | Admin, owner |
|---|---|---|
| See tasks of projects they can read | yes | yes |
| Create a task | if they can write to the repo on GitHub | same |
| Message, stop, delete | own tasks | all |
| Approve a preview config, enter project secrets | no | yes |
| Approve a fork PR | no | yes, with write access to the repo |
| Edit limits, runners | no | yes |
| Add, pause, limit or delete workspace AI keys | no | yes |
| Add, pause or delete their own AI keys | yes | yes |

### 13.1 Many users and projects

| Question | Answer |
|---|---|
| Who sees what? | A workspace is a team. Nothing crosses from one workspace to another. Inside it, people see the projects they can read on GitHub. |
| Any kind of project? | Yes, if `.shiplog/preview.yml` describes it. Nothing in the product is written for MindForge; it is only the first test. |
| Two people working on one project? | Each task has its own branch, preview and data, so they do not affect each other. |
| Who pays for the agent? | Each person's own login. A workspace may also add a shared **API key**. Personal CLI logins are never shared. |
| Can one person use up everything? | No. There are limits for the install, the workspace and the person, and waiting tasks take turns between people. |
| Where does it run? | On the install's shared machines, or on a workspace's own machines. A project can be tied to certain machines. |

### 13.2 Three ways to run it

| Way | Who shares the machines | Isolation needed | When |
|---|---|---|---|
| Personal | One person | Containers | Version 1 |
| Team, self-hosted | People who trust each other | Containers, limits, separate data | Version 1 |
| Public service | Strangers | A small virtual machine for each task, or separate machines for each workspace | Later; the design leaves room for it |

A task uses **its creator's** agent login. If someone else sends a message, it uses that person's login, or asks them to add one.

## 14. Version 1

- Dashboard: task list, create with templates, chat, progress, preview, changes, logs, compare, stop, restart, delete
- Agents: Claude Code, Codex
- Git: GitHub; PR creation; preview link on the PR; previews for PRs opened elsewhere; fork approval
- Many users, workspaces and projects, with limits and fair turns
- One or more machines; a task stays on the machine where it started
- Runtime: Kubernetes, built first; plain Docker, added before the public release
- Data: Postgres, Redis, MinIO
- Speed: prepared project images, waiting workspaces, sleep and wake
- Limits on memory, time and number of running previews

**Version 2:** click an element in the preview and describe the change; more agents; GitLab; cost tracking; tasks across several repos; the browser agent testing each preview; tasks from a GitHub issue or on a schedule.

**Later:** team budgets; moving a task between machines; stronger isolation for untrusted code.

**Not planned:** a code editor, production deploys, app hosting, running strangers' code safely in ordinary containers.

## 15. Version 1 is done when

1. A new user goes from install to a first preview of the sample project using only the README.
2. A MindForge task goes prompt → live preview → edit → PR → merge → cleanup without a terminal.
3. Three tasks of one project run at once, and each sees only its own data.
4. After delete, no container, network, volume, database, login, bucket or proxy route of the task remains. Tests prove it, including after the runner is killed halfway.
5. No GitHub token and no model API key can be read inside a task's containers.
6. Switching a task from Claude to Codex keeps the code, the preview and a readable history.
7. Two users in different workspaces, with different projects, work at the same time. Neither can see or reach the other's tasks, previews, data or keys, and a user with many tasks does not block the other.
8. A second machine can be added without changing the first, and new tasks use it.
9. Every state in section 11 can be reached in a test, and the screen matches it.

Speed goals. These are guesses until milestone 1 measures them on MindForge:

| Moment | Goal |
|---|---|
| Start pressed → agent's first output, waiting workspace | 10 seconds |
| Start pressed → preview live, waiting workspace | 60 seconds |
| Saved frontend change → visible | 3 seconds |
| Sleeping preview → answers | 30 seconds |

## 16. Open questions

| Question | This spec assumes |
|---|---|
| Does the maintainer's hosted instance offer tasks? | No, only self-hosted installs |
| Should finished tasks' chats be deleted after a time? | Kept until the task is removed from the list |
| Is the feature called "Tasks"? | Yes |
