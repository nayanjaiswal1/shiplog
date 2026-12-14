---
name: test-audit
description: Audit a project's test suite (unit, integration, e2e) for redundant tests, weak tests, and missing high-risk coverage. Report only, no code changes. Use when the user says /test-audit, "audit our tests", "which tests are redundant", "what tests are missing", or "is our coverage meaningful".
---

# Test audit

Goal: a short ranked report answering three questions:
1. Which tests can be **deleted or merged** (redundant)?
2. Which tests are **weak** (they run code but would not catch a real bug)?
3. Which **important behaviours have no test** (gaps, ranked by risk)?

Coverage % is not the goal. Do not report it as a quality signal. A line that runs without an assertion counts as untested.

Report only. Change no code until the user approves specific items.

Optional args: a path or package to scope the audit (default: whole repo).

## Steps

### 1. Inventory (haiku subagent)
Map the test suite. For each package/module, list:
- Its test files and their layer (unit / integration / e2e).
- Rough test count and the main behaviours under test.
- The test commands and CI config: what runs on every push, on merge, and nightly.
Reply as a compact table, not file dumps.

### 2. Redundancy and weak tests (sonnet subagent per area, in parallel)
Flag a test when:
- **Cross-layer duplicate:** the same behaviour is asserted at unit, integration and e2e level. Keep the cheapest layer that catches the bug. E2E covers user flows, not every validation rule.
- **Same-layer duplicate:** two tests have the same setup and assertions with only trivially different input. Table-driven tests should be merged.
- **No real assertion:** it only checks `err == nil`, a 200 status, "renders without crashing", or a snapshot nobody reads.
- **Tests the mock:** the assertions verify mock wiring, not behaviour.
- **Tests the framework or library:** e.g. that JSON marshals, that a router routes.
- **Tautology:** the expected value is computed with the same code under test.
- **Flaky or slow:** uses sleeps, real time, ordering assumptions, or has a disproportionate runtime for what it checks.

### 3. Gaps by risk (sonnet subagent)
List high-risk behaviours and check whether a test would **fail** if each one broke. Cite the test, or report "none":
- Money: currency units, rounding, refunds, credits, double-charge.
- Auth, session and permission checks on every protected route, including the negative case (wrong role is denied).
- Multi-tenancy: can tenant A read or modify tenant B's data?
- Concurrency: counters, quotas, idempotency, races on read-modify-write.
- Input validation at trust boundaries, plus SSRF and upload limits.
- Migrations: up/down, and backfill on existing data.
- External calls: timeout, retry, and failure paths (AI, payments, email).
- Error paths: does the handler return the right status and leave no partial writes?

### 4. Bug history cross-check (sonnet subagent)
Read `C:\Users\jaisw\bugfix-log.md` (only entries for this project) plus any project docs of known bug patterns (e.g. `docs/ai-pattern-learnings.md`). For each fixed bug, find the regression test that would catch it coming back. Report every bug that has none. This is the highest-value gap list.

### 5. Optional mutation check
Only if the user asks, and only on 1–3 critical packages named in step 3:
- Go: `gremlins unleash ./path` or `go-mutesting`
- JS/TS: Stryker
- Python: mutmut

Surviving mutants are proof of weak tests. Do not run it repo-wide; it is slow.

## Rules for subagents
- Always set `model`. Each prompt is self-contained and states: scope, the checklist above, and "reply in max 15 lines".
- Every finding cites `file:line`. No finding without a citation.
- Before calling a test redundant, confirm that the other test really asserts the same thing. Overlapping setup alone does not count.

## Output format

```
## Test audit — <project> — <date>

### Delete / merge (est. time saved: Xs)
- file:line — <test> — duplicates <file:line> — keep <which>

### Weak (runs code, catches nothing)
- file:line — <test> — <why> — fix: <one-line>

### Missing (ranked by risk)
1. <behaviour> — risk: <what breaks in prod> — add at <layer> in <file>

### Bugs with no regression test
- <date> <bug> — suggested test location

### CI speed
- <what to move to nightly / run only on affected packages>
```

Keep it under ~60 lines. End by asking which items to apply.
