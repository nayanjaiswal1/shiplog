---
paths:
  - "frontend/**/*.tsx"
  - "frontend/**/*.css"
---

## Responsive (day 1)

Breakpoints: `sm` 640 (2-col forms, compact 14px root font), `lg` 1024 (sidebar + two-column pages). Mobile-first (unprefixed first). Below `lg`: sticky top bar with the nav row (`frontend/app/(app)/layout.tsx`); `lg+`: sidebar.
1. Touch targets ≥44px: `Button` sizes already are (`h-11`, compact only from `lg`); `.touch-target` for anything else
2. `h-dvh`/`min-h-dvh`, never `h-screen`; `w-full`, never `w-screen`
3. List tables (row = record): `.data-table` inside `.table-cards`, every cell after the first gets `data-label`; below 640px rows become stacked cards
4. Long strings (repo names, slugs, tokens, PR titles): `min-w-0` on the flex/grid item plus `truncate` or `break-all`
5. No bare `w-[Npx]`; use `w-full sm:w-[Npx]`
6. Colours only from tokens in `frontend/app/globals.css`; no `dark:` variants (each token is a `light-dark()` value)
7. Check 375px and 1440px, light and dark, before calling UI done. Design reference: `docs/design-language.md`
