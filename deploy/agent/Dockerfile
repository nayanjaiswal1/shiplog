# The coding agent container of a task (SHIPLOG_AGENT_IMAGE): the toolchain image plus a pinned
# Claude Code CLI. It runs `sleep infinity`; the runner starts one `claude -p` per message through
# Kubernetes exec. The CLI reaches only the runner's model gateway (ANTHROPIC_BASE_URL) with a
# pass valid for one turn; the model key never enters this image or its containers.
# git comes from the toolchain image: /code is a git repository (branch `shiplog`, tag
# `shiplog-base`) the agent may commit to, but no GitHub token ever enters this container, so it
# cannot push. The runner commits what is left after each turn and pushes from a separate Job.
# The pinned version is the one coding/claude's parser is written against; bump both together.
# Built by CI after the toolchain image as ghcr.io/<owner>/shiplog-agent:{main,sha-<commit>}.
ARG BASE=ghcr.io/nayanjaiswal1/shiplog-toolchain:main
FROM ${BASE}
USER root
RUN npm install -g --prefix /usr/local @anthropic-ai/claude-code@2.1.341 \
 && npm cache clean --force \
 && claude --version
USER 1000:1000
