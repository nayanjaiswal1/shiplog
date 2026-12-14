FROM node:26-alpine AS build
WORKDIR /app
RUN npm install -g bun@1.4.5
COPY package.json bun.lock ./
RUN bun install --frozen-lockfile
COPY . .
# Rewrites (/api, /mcp -> backend) are baked into the build, so BACKEND_URL must be set here too.
ARG BACKEND_URL=http://backend:8080
ARG APP_URL
ENV BACKEND_URL=$BACKEND_URL APP_URL=$APP_URL NEXT_TELEMETRY_DISABLED=1
RUN bun run build

FROM node:26-alpine
WORKDIR /app
ENV NODE_ENV=production PORT=3000 HOSTNAME=0.0.0.0 NEXT_TELEMETRY_DISABLED=1
COPY --from=build --chown=node:node /app/.next/standalone ./
COPY --from=build --chown=node:node /app/.next/static ./.next/static
USER node
EXPOSE 3000
CMD ["node", "server.js"]
