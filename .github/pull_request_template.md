## In plain words

<!-- For someone who does not read code: what changed, and why. shiplog shows this on the project's "What changed" page. -->

## What and why

<!-- What this changes and the problem it solves. Link the issue, if any. -->

## How it was checked

- [ ] `make check` (Go vet, gofmt and tests; frontend lint, typecheck and tests)
- [ ] Database tests ran with `TEST_DATABASE_URL` set (not skipped)
- [ ] Cluster tests (`//go:build cluster`): compile with `go vet -tags=cluster ./...`; ran against a cluster, or say why not
- [ ] Screens: seen at 375 px and desktop width, light and dark (UI changes only)

<!-- Anything checked by hand, with what you saw. -->

## Docs and spec

- [ ] Docs, `docs/tasks/config.md` or the spec in `openspec/` updated, or not needed because:

## Safety

- [ ] No secrets, tokens, keys or personal data in the code, tests, fixtures or screenshots
- [ ] Touches credentials, push, delete, approval or network rules: a person must review it (say which)
