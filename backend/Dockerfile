# syntax=docker/dockerfile:1
# Build: docker build --ssh default=<key with read access to nayanjaiswal1/kit> backend
FROM golang:1.26-alpine AS build
RUN apk add --no-cache git openssh-client \
 && mkdir -p -m 700 /root/.ssh && ssh-keyscan github.com >> /root/.ssh/known_hosts \
 && git config --global url."ssh://git@github.com/nayanjaiswal1/".insteadOf "https://github.com/nayanjaiswal1/"
ENV GOPRIVATE=github.com/nayanjaiswal1/*
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=ssh go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /shiplog ./cmd/shiplog

# Headless Chrome for the browser agent (/agent); test runs use the separate chrome pod.
# ponytail: runs as root, so chromedp starts Chrome with --no-sandbox; the agent's
# egress proxy is the boundary. Run as non-root once the node allows user namespaces.
FROM chromedp/headless-shell:latest
COPY --from=build /shiplog /shiplog
ENV SHIPLOG_CHROME_PATH=/headless-shell/headless-shell
EXPOSE 8080
ENTRYPOINT ["/shiplog", "serve"]
