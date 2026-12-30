# Your first task

From a fresh install to a coding agent's change running in a live preview, then a pull request.
It follows the journey of the [spec](tasks/spec.md#6-user-journey). Each step names the screen
it happens on. It takes about 20 minutes, most of it waiting for the first preview to build.

You need:

- shiplog installed with `deploy/local/install.sh` ([install.md](install.md)), or hosted with a
  runner ([hosting.md](hosting.md), [deploy/runner](../deploy/runner/README.md));
- a GitHub account, and a repo of yours to try it on;
- a Claude (Anthropic) or OpenAI API key. Each message to the agent is billed by the provider to
  that key.

## 1. Install: the terminal

```sh
deploy/local/install.sh
```

At the end it prints a link, `http://localhost:3000/setup#token=…`. Lost it?
`grep SHIPLOG_SETUP_TOKEN deploy/local/.env` gives the token.

## 2. Create your GitHub App: the Setup page

1. Open the link. The **Setup token** field is already filled in.
2. Choose **Your account**, or **An organization** and type its login.
3. Press **Create GitHub App**. GitHub shows the App it will create; confirm its name. GitHub
   sends you back, and shiplog stores the App's keys encrypted and restarts itself in a few
   seconds.
4. **Turn off "Expire user authorization tokens"** on GitHub. The Setup page links to the App's
   settings (your Settings, or the organization's, then Developer settings, GitHub Apps, the new
   App, General). The App's creation cannot set this, and without it everyone is signed out every
   8 hours.

## 3. Sign in and install the App: the Sign-in page, then GitHub

1. Press **Sign in with GitHub** and allow the App.
2. Install the App on the repos you want previews of; the dashboard offers the install link.
   Choose only those repos, not all of them.

## 4. Check what is missing: Get started

**Get started** (in the menu) lists six checks: GitHub App created, GitHub App installed, a runner
is online, network blocking works, the runner has enough memory, and a coding agent key. Each one
that needs you says what to do and links to the place to do it. With the local install the runner
comes up by itself; it takes no task until its network check passes.

## 5. Add a model key: Settings, Coding agents

1. Open **Coding agents** in the menu and press **Add key**.
2. Give it a name, choose who can use it (only you, or the whole workspace), pick the provider
   (Anthropic for Claude Code, OpenAI for Codex), and paste the key.
   shiplog asks the provider once whether the key works, then stores it encrypted.
3. Optional: a daily token limit, allowed models, and which projects may use it.

The key never enters a task's container: the agent gets a short-lived pass that only the runner's
gateway can swap for the key ([security](tasks/security.md#5-model-credentials)).

## 6. Pick a repo: New project

1. **Projects**, then **New project**.
2. Type a name, keep the suggested slug, and list your repo as `owner/name` under **Repos**.
3. Press **Create project**.

No repo of your own? Copy [examples/notes](../examples/notes/README.md) into a new GitHub repo
(its `.shiplog/` folder must be at the repo's root), install the App on it as in step 3, and use
that repo here. It already has a `.shiplog/preview.yml`, so skip to step 8.

## 7. Draft the config: Preview settings

A preview runs what `.shiplog/preview.yml` in the repo says ([reference](tasks/config.md)).

1. On the project's page press **Preview settings**.
2. Under **Preview config**, pick the repo and your key, and press **Draft it for me**. shiplog
   reads the repo's README, manifests and Dockerfiles through GitHub (never `.env`), and the
   model writes a file. Nothing from the repo runs.
3. Read what it will run: services, ports, data, install commands and the secrets it needs. Add
   any secret it lists under **Project secrets** on the same page.
4. Press **Create the file on GitHub**. GitHub opens its new-file page with the draft filled in;
   commit it to the default branch. Or press **Copy** and commit it yourself.

## 8. Start a preview and approve the config: Tasks, then the task page

1. Open **Tasks** and press **Start preview** (or **Start preview** on the project's page).
2. Pick the project, the repo and the branch (the default branch is fine).
3. Under **What should Claude do?** write the first task, for example "Add a delete button
   to each note", and pick your key. Claude Code is the default agent; the task's settings switch
   it to Codex.
4. The panel shows what will be created and why: the task's own database or a copy of a shared
   one, and the memory it gets. Press **Start preview**.
5. The task page opens in **Needs approval**: it shows `.shiplog/preview.yml` exactly as
   committed, with its sha256. An owner or admin reads it and presses **Approve and run**.
   **Nothing from the repo runs before this.** The approval holds for this exact file; any
   change to it needs a new approval.

The first start installs the project's packages and builds its database template, so it takes
minutes. Later tasks of the same project start from the kept result.

## 9. Watch the agent and open the preview: the task page

1. The chat shows the agent's messages, the tools it runs and the files it changes as they happen.
2. When the task is **Ready**, press **Open preview**. The preview opens in a new tab at its own
   link (with the local install, `http://<name>.preview.localhost:8090`). Your edits show without
   a restart: the services run with live reload.
3. Send another message to ask for changes; it is delivered when the agent finishes its current
   step, or press **Stop** first.

## 10. Push and open a pull request: the task page

1. Press **Create PR**. Check the branch name and the title, then press **Push and create PR**.
2. shiplog pushes the agent's commits to that new branch (never to the base branch, never with
   force) and opens the pull request. The pull request gets one comment with the preview link.
3. More messages after that? Press **Push changes**; the same pull request and preview link
   update.
4. When the pull request is merged or closed, the task's containers and data are removed. The
   task record, its chat and the pull request link stay.

## When something goes wrong

- A failed task says why on its page; a missing secret links to the project's secrets.
- A task that fails before its preview was ever ready frees its slot for the next one. Changing the project's secrets, approving its config or messaging it queues it again.
- The local install: [install.md, Troubleshooting](install.md#troubleshooting).
- Still stuck: open a bug report, with secrets removed from anything you paste. A security problem
  goes through [SECURITY.md](../SECURITY.md), not an issue.
