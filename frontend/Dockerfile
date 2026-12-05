# syntax=docker/dockerfile:1
# Build: docker build --ssh default=<key with read access to nayanjaiswal1/kit> frontend
FROM node:26-alpine AS build
RUN apk add --no-cache git openssh-client \
 && mkdir -p -m 700 /root/.ssh && ssh-keyscan github.com >> /root/.ssh/known_hosts \
 && npm install -g bun@1.4.5
WORKDIR /app
COPY package.json bun.lock ./
RUN --mount=type=ssh bun install --frozen-lockfile
COPY . .
# Rewrites (/api, /mcp -> backend) are baked into the build, so BACKEND_URL must be set here too.
# SHIPLOG_PUBLIC_URL is read at runtime: one image serves any domain.
ARG BACKEND_URL=http://backend:8080
ENV BACKEND_URL=$BACKEND_URL NEXT_TELEMETRY_DISABLED=1
RUN bun run build

FROM node:26-alpine
WORKDIR /app
ENV NODE_ENV=production PORT=3000 HOSTNAME=0.0.0.0 NEXT_TELEMETRY_DISABLED=1
COPY --from=build --chown=node:node /app/.next/standalone ./
COPY --from=build --chown=node:node /app/.next/static ./.next/static
USER node
EXPOSE 3000
CMD ["node", "server.js"]
