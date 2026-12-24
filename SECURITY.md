# Security

## Reporting a problem

Please do not open a public issue, discussion or pull request for a security problem.

Report it privately on GitHub: open this repository's **Security** tab and choose **Report a vulnerability**. Only the maintainer sees the report. You get an answer there, and the fix and its advisory are agreed with you before anything is public.

What helps:

- what an attacker can do, and what they need first (a member account, a task, a preview link, a fork PR, nothing);
- the steps to show it, as small as you can make them;
- the commit you tested (`git rev-parse HEAD`) and how shiplog was installed (local install, Kubernetes runner, other);
- logs or requests, with every token, key and password removed.

Please give a reasonable time to fix it before you talk about it in public.

## Supported versions

shiplog has no releases yet. Only the latest `main` gets security fixes; please check that a problem still happens there before you report it.

## What container isolation does not protect against

A coding agent in shiplog runs commands nobody checked, on code that may hold hidden instructions, so shiplog treats it as untrusted. It works in a container that holds the task's own code and test data and no GitHub token or model key. That limits mistakes and ordinary misuse. It does not stop everything:

- **A kernel exploit.** Containers share the machine's kernel. Someone with a working kernel exploit can leave the container. Version 1 is for people and teams who trust each other; it is not a service for strangers.
- **Sending out what the agent can see.** The agent has internet access, so it can send away the task's code and test data. Do not put real customer data in seeds.
- **CLI logins.** If you connect your own Claude or Codex subscription instead of an API key, the agent can read that login, because the CLI itself must read it. After a suspected leak, sign out at the provider too; deleting it in shiplog is not enough.
- **Secrets in another form.** Known secret values are hidden in logs and chat, but a changed form (base64, split up) can still get through.
- **The machine the runner uses.** On Kubernetes the runner creates and deletes its own namespaces; a separate cluster is safer than one that also runs production. The local install runs k3s as a privileged container, so whoever can create tasks there should be someone you would trust on that machine.
- **Production systems.** shiplog cannot tell a production server from a test one. If you point a preview at an external server, the agent can reach it.

The full threat model, every answer and the test that proves it: [docs/tasks/security.md](docs/tasks/security.md).
