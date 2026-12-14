---
name: ai-bug-guard
description: Mandatory pre-flight and post-flight checklist for ANY code change (feature, fix, refactor, UI, API, migration, deploy config, tests). Prevents the recurring AI-code bugs found in the user's bugfix log - duplication, FE/BE contract drift, happy-path-only code, deploy/env blindness, tenant/security gaps, desktop-only UI, unbounded lists, domain-invariant errors, dead code, stale framework knowledge, fake tests. Use on every coding task.
---

# ai-bug-guard

Derived from ~200 entries in `C:\Users\jaisw\bugfix-log.md`. Run PRE before writing code, POST before saying "done". Only apply the lines relevant to the change; skip the rest silently. Report a violation only if found.

## PRE (before writing)
1. **Reuse search (top bug, ~25%)** - grep the repo for an existing helper/component/type/constant doing the same thing (decodeJSON, claims, balance math, tabs, icons, cursor codecs, column lists). Reuse it. If the same logic now exists twice, hoist it to one shared place in this change. Don't leave "helper is unexported" style comments - export it.
2. **Contract first** - open the other layer's real DTO/handler/type before writing the call. Never guess field names, envelopes (paginated vs array), value ranges (0-1 vs 0-100), or ID types. Prefer generated/shared types.
3. **Current docs** - for a library/model/API version-sensitive feature (Tailwind v4, Next 15, React Query, Gemini/Claude model IDs), check installed version/docs instead of memory.
4. **Spec gaps** - if the prompt omits copy, numbers, pricing, product claims, or "no external services"-type constraints, ask or use neutral placeholders marked as such. Never invent business content (fake badges, "Need X/day").

## WRITE
5. **No happy-path-only** - no `_ =` / `.catch(()=>{})` swallowed errors; wrap `Promise.all` (use allSettled) for non-critical calls; handle API-down, empty, null, 4xx/5xx, webhook/retry/idempotency paths; DB error != user error.
6. **Types at the boundary** - empty string -> uuid param, nil slice -> JSON null/SQL NULL, text vs uuid joins, UTC `toISOString` date shifts, int/float money. Return `[]` not null.
7. **Security/tenant** - every read/write scoped by org/user; authz on every endpoint; no secrets, placeholder domains, or `0.0.0.0` URLs committed; consent/feature flags checked; hash with salt; dev seeds never run in prod. Ask adversarially: "as another org / unauthenticated, how do I read this?"
8. **Scale** - list endpoints paginated + bounded; no N+1; no serial awaits across regions where parallel works; stream big exports; no `router.refresh()`/refetch-all in loops.
9. **Domain invariants** - state the invariant (transfer credits both sides, no double counting, partial vs full period) and check the math against it.
10. **UI** - works at 390px and dark mode; contrast of toggles/buttons/charts; menus not off-screen; reuse existing design-system components.
11. **Deploy/env** - nothing written to ephemeral disk; env from config; no stale committed `dist`; migrations safe on legacy prod DB; no circular imports at boot.

## POST (before "done")
12. **Run it** - compile/typecheck/lint, run the changed path for real (not "Docker off", not "no panic" tests). For UI, view it. If it cannot be run, say exactly what was not verified.
13. **Tests must fail when behavior breaks**, test the real function (not a copy), and never touch real data.
14. **Prune** - delete what you replaced: dead code, unused imports/exports, old module left beside the new one. No stubs, no TODOs, no flag parsed but unused. Go: `deadcode -test ./...`; frontend: `bun x knip` - check nothing you touched is listed.
15. **Dedupe check** - re-grep for the logic you just wrote; if it exists elsewhere, merge.
16. **Log** - after a confirmed fix/refactor, append to `C:\Users\jaisw\bugfix-log.md` per global rules (UTF-8 explicitly, never edit old entries). If the bug fits a class above, name the class so counts stay exact.

## Output
End with one line: `ai-bug-guard: <checks that mattered / violations fixed / not verified>`.
