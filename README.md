# shiplog

shiplog does two things for the GitHub repos of a project:

- **Release tracking.** It reads pull requests, tags, issues and CI runs from GitHub and shows
  what was built, fixed, tested and released between two versions. An MCP server lets your own
  AI tool (Claude, Cursor, Copilot) turn those facts into release notes, docs and test cases.
- **Tasks.** You write a prompt; a coding agent (Claude Code or Codex) edits the project in an
  isolated container on Kubernetes, and you watch a live preview of the running app change.
  When you like the result, shiplog pushes a branch and opens a pull request with the preview link.

GitHub stays the source of truth. Your code, keys and data stay on your machine or cluster,
apart from what goes to GitHub and to the model provider you choose.

![Comparing two releases of a project](docs/screenshots/compare-features-desktop-light.png)

More screens at desktop and mobile width, light and dark: [docs/screenshots](docs/screenshots).

## Status

Pre-release. Nothing is published yet, and two things stop a stranger from running it today:

- The shared library `kit` (`github.com/nayanjaiswal1/kit`) is private, so the code cannot be
  built without read access to it.
- The container images on GHCR are not public, so the installer cannot pull them without
  `docker login ghcr.io` and access.

Until that changes, installing needs access the maintainer gives. The one-command install and the
guided GitHub setup exist, but have not yet been proven on Docker Desktop or with a stranger's
GitHub account. Progress: [open-source checklist](docs/open-source.md) and
[roadmap](docs/tasks/roadmap.md).

## Install

One command runs shiplog with its preview runner in Docker on your machine. It needs Docker with
at least 6 GiB of memory and Docker Compose 2.20 or later, and listens on `127.0.0.1` only.

```sh
deploy/local/install.sh            # add --build to build the images from this checkout
```

It prints a link to a setup page that creates your own GitHub App. Requirements, flags, upgrades
and uninstall: [docs/install.md](docs/install.md). To run it on a server or your own cluster:
[docs/hosting.md](docs/hosting.md).

## Your first task

[docs/first-task.md](docs/first-task.md) walks through it, screen by screen: create the GitHub
App, add a model key, pick a repo, let shiplog draft and you approve its
[`.shiplog/preview.yml`](docs/tasks/config.md), write a prompt, open the preview, then push and
open a pull request.

No project of your own to try? Copy the small notes app in [examples/notes](examples/notes/README.md)
into a new repo and start there.

## Security

Coding agents run in restricted containers that hold no model key or GitHub token and cannot reach
private networks, but containers share the machine's kernel, so this stops mistakes and ordinary
misuse, not a skilled attacker with a kernel exploit, and the agent can still send out the code and
test data it works on. Use it with people you trust, keep real customer data out of seeds, and read
[SECURITY.md](SECURITY.md) for the full limits and how to report a problem privately.

Full design: [docs/tasks/security.md](docs/tasks/security.md).

## Documentation

All docs are Markdown in this repo: [docs/README.md](docs/README.md) is the index.

## Contributing

Developer setup, layout, coding rules and how to send a pull request:
[CONTRIBUTING.md](CONTRIBUTING.md). Everyone taking part follows the
[code of conduct](CODE_OF_CONDUCT.md).

## Licence

[Apache-2.0](LICENSE).
