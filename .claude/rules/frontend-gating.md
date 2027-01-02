---
paths:
  - "frontend/**/*.ts"
  - "frontend/**/*.tsx"
---

## Access

shiplog has no plans or feature flags yet. Data belongs to a workspace (personal, or a team linked to a GitHub App installation); the user's active workspace is stored server-side. The Go API enforces access on every route (`RequireAuth` + `RequireCSRF` + workspace middleware, workspace- and membership-scoped queries, mirrored GitHub repo access). The UI never decides access on its own:
- Pages under `frontend/app/(app)/` load data with `apiGet`; a 401 sends the user to `/login`, a 404 (including a project in another workspace or with a repo the user cannot read) renders not-found.
- Role-gated controls (owners/admins manage projects, repos and members) read the role from `activeWorkspace()` in `lib/workspace.ts` on the server and pass it down; members never get the buttons, and the API answers 403 anyway.
- `frontend/proxy.ts` refreshes the session before rendering; only `/login`, `/setup` (first-run GitHub App setup; the API checks the setup token), `/auth/callback`, `/auth/github`, `/api/`, `/mcp`, `/.well-known/` and the OAuth endpoints `/oauth/token|register|revoke` are public (`/oauth/authorize` is the signed-in consent page).
- Hiding a button is UX, not security: the matching API route must reject the call too.

When gating arrives, gate on the server first and pass the result down as props; no client-side fetch of access config.

<!-- BEGIN:nextjs-agent-rules -->

# This is NOT the Next.js you know

This version has breaking changes — APIs, conventions, and file structure may all differ from your training data. Read the relevant guide in `node_modules/next/dist/docs/` (resolved from this file's directory; in monorepos the `next` package may not be visible from the repo root) before writing any code. Heed deprecation notices.

<!-- END:nextjs-agent-rules -->

<!--VITE PLUS START-->

# Vite+

Toolchain CLI is `vp` (`vp help`). `vp <name>` is a built-in; `vp run <name>` runs a `package.json` script / `vite.config.ts` task. Lint with `bun run lint` (`vp lint .`), test with `bun run test`. Docs: `node_modules/vite-plus/docs`.

<!--VITE PLUS END-->
