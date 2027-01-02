# The coding agent container of a task (SHIPLOG_AGENT_IMAGE): the toolchain image plus the pinned
# Claude Code and Codex CLIs. It runs `sleep infinity`; the runner starts one `claude -p` or
# `codex exec` per message through Kubernetes exec, so switching agent never restarts the pod.
# Each CLI reaches only the runner's model gateway (ANTHROPIC_BASE_URL, OPENAI_BASE_URL) with a
# pass valid for one turn; no model key ever enters this image or its containers. Codex keeps its
# sessions in $HOME/.codex on the persistent home.
# git comes from the toolchain image: /code is a git repository (branch `shiplog`, tag
# `shiplog-base`) the agent may commit to, but no GitHub token ever enters this container, so it
# cannot push. The runner commits what is left after each turn and pushes from a separate Job.
# The pinned versions are the ones coding/claude's and coding/codex's parsers are written
# against; bump each together with its parser and testdata.
# Built by CI after the toolchain image as ghcr.io/<owner>/shiplog-agent:{main,sha-<short>}.
ARG BASE=ghcr.io/nayanjaiswal1/shiplog-toolchain:main
FROM ${BASE}
USER root
RUN npm install -g --prefix /usr/local @anthropic-ai/claude-code@2.1.341 @openai/codex@0.147.0 \
 && npm cache clean --force \
 && claude --version \
 && codex --version
USER 1000:1000
