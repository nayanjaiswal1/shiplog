# The runner's default image (SHIPLOG_DEFAULT_IMAGE) and the tool image of a Job's upload step:
# Go, Node 22 and Bun, Python 3, git, psql, curl, tar and gzip on Debian bookworm.
# Tools live outside /home/sl, which is an empty volume in task pods; what a project installs
# there (Go modules, Bun globals) is kept by prepare. Built by CI as
# ghcr.io/nayanjaiswal1/shiplog-toolchain:{main,sha-<short>} (first 7 characters of the commit).
FROM golang:1.26.5-bookworm AS go
FROM node:22.12.0-bookworm-slim AS node
FROM oven/bun:1.4.5-debian AS bun

FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates curl git gzip postgresql-client python3 tar \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --gid 1000 sl \
 && useradd --uid 1000 --gid 1000 --home-dir /home/sl --create-home --shell /bin/sh sl
COPY --from=go /usr/local/go /usr/local/go
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
COPY --from=bun /usr/local/bin/bun /usr/local/bin/bun
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
 && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx \
 && ln -s bun /usr/local/bin/bunx \
 && /usr/local/go/bin/go version && node --version && npm --version && bun --version
ENV HOME=/home/sl \
    GOPATH=/home/sl/go \
    PATH=/home/sl/go/bin:/home/sl/.bun/bin:/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
USER 1000:1000
WORKDIR /home/sl
CMD ["sh"]
