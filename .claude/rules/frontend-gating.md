---
paths:
  - "frontend/**/*.ts"
  - "frontend/**/*.tsx"
---

## Access

shiplog has no plans or feature flags yet. Every project, repo, sync run and MCP token belongs to one user, and the Go API enforces that on every route (`RequireAuth` + `RequireCSRF`, owner-scoped queries). The UI never decides access on its own:
- Pages under `frontend/app/(app)/` load data with `apiGet`; a 401 sends the user to `/login`, a 404 (including another user's project) renders not-found.
- `frontend/proxy.ts` refreshes the session before rendering; only `/login`, `/auth/callback`, `/api/` and `/mcp` are public.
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
