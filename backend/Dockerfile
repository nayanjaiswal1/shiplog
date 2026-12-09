# syntax=docker/dockerfile:1
# Build: docker build --ssh default=<key with read access to nayanjaiswal1/kit> [--build-arg VERSION=...] backend
# One image, two roles: `serve` (API, default) and `worker` (sync jobs, test replays).
FROM golang:1.26-alpine AS build
RUN apk add --no-cache git openssh-client \
 && mkdir -p -m 700 /root/.ssh && ssh-keyscan github.com >> /root/.ssh/known_hosts \
 && git config --global url."ssh://git@github.com/nayanjaiswal1/".insteadOf "https://github.com/nayanjaiswal1/"
ENV GOPRIVATE=github.com/nayanjaiswal1/*
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=ssh go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /shiplog ./cmd/shiplog

# Headless Chrome for the browser agent (/agent live sessions and test replays);
# AI test runs use the separate chrome pod. Non-root, so Chrome cannot use its
# sandbox without user namespaces: it runs with --no-sandbox and the agent's
# egress proxy is the boundary.
FROM chromedp/headless-shell:latest
COPY --from=build /shiplog /shiplog
# headless-shell ships no CA bundle; without it every outbound HTTPS call (GitHub login, sync) fails.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
ENV SHIPLOG_CHROME_PATH=/headless-shell/headless-shell SHIPLOG_CHROME_NO_SANDBOX=1 HOME=/tmp
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/shiplog"]
CMD ["serve"]
