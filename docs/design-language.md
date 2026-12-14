# shiplog design language

shiplog is a working tool for engineers, testers and release owners. People open it to answer one question fast: *what shipped between these two versions, and is it tested and documented?* The UI should read like a well-kept ship's log: dense, precise, dated, every line traceable to its source.

## What we studied

| Product | What we take | What we leave |
|---|---|---|
| Linear | Dense single-line rows, a quiet sidebar, keyboard-first, status shown by small glyphs instead of big badges | Custom cursors and heavy motion |
| Vercel (deployments) | One status dot per row, mono for hashes and versions, relative time with the absolute time on hover | Marketing gradients |
| GitHub Releases / compare | `from...to` as the main object, tags as mono chips, every claim links back to the PR | Long markdown bodies on the list page |
| Sentry (issues) | Severity as a left rule + label, counts in tabular numerals, evidence links under each finding | Charts on every page |
| Graphite (PR stacks) | Compact PR rows: number, title, state chip, nothing else unless asked | Stack-specific chrome |

## Direction: the release ledger

- **One memorable element:** the release strip on Compare: a large `v0.3.0 → v0.4.0` in mono over a single proportional bar of new / changed / fixed / removed / other, labelled directly. Everything else stays quiet.
- **Releases are a timeline**, not cards: a vertical rail with one node per tag (date, PR count, "compare with previous"), topped by an *Unreleased* node.
- **Rows, not tiles.** Lists are tables or divided lists with hairline separators. Cards only group a section.
- **Every fact cites its source.** PR numbers, tags and evidence are links to GitHub; classification rules are shown in small text ("via conventional title").

## Tokens

Shared with MindForge (`frontend/app/globals.css`), so `frontend/shared` can later move into a library both apps use. Each colour is one `light-dark()` value; `html[data-theme]` forces a theme, otherwise the OS decides.

| Role | Light | Dark | Use |
|---|---|---|---|
| background | slate-50 `hsl(210 40% 98%)` | `hsl(222 47% 8%)` | page |
| card | white | `hsl(221 39% 11%)` | sections, table body |
| sidebar | `hsl(210 40% 96%)` | `hsl(222 47% 7%)` | app rail, auth brand panel |
| primary (ink blue) | `hsl(225 41% 29%)` 11:1 on white | `hsl(225 65% 74%)` | links, primary buttons, focus ring, selected pill |
| muted-foreground | `hsl(215 19% 35%)` 7.2:1 | `hsl(218 11% 65%)` | secondary text |
| border | `hsl(214 32% 91%)` | `hsl(215 28% 17%)` | hairlines |
| input | `hsl(240 4% 56%)` 3.4:1 | `hsl(20 6% 40%)` | control edges (WCAG 1.4.11) |
| success / warning / destructive | green-700 / amber-800 / red-700 | lighter steps | status |

**Change categories** always pair a colour with a glyph and a word, never colour alone:

| Category | Glyph (lucide) | Colour token |
|---|---|---|
| New | `Plus` | `cat-new` (green) |
| Changed | `PenLine` | `cat-changed` (ink blue) |
| Fixed | `Wrench` | `cat-fixed` (amber) |
| Removed | `Minus` | `cat-removed` (red) |
| Other | `Circle` | `muted-foreground` |
| Unclassified | `CircleHelp` | `muted-foreground` |

## Type

- **Plus Jakarta Sans** for UI text, **JetBrains Mono** for versions, PR numbers, repo names, tokens and code. Same pair as MindForge.
- Compact density: the root font size is 14px (`html { font-size: 87.5% }`), so every rem shrinks together.
- Scale: page title 1.5rem semibold, section title 1rem semibold, body 1rem, meta 0.857rem, micro 0.75rem. Counts use `tabular-nums`. Headings use `text-wrap: balance`.

## Density and layout

- App shell: a 15rem sidebar on `lg+` (brand, nav, theme, account); a top bar with the same nav below `lg`.
- Content max width 72rem, left-aligned beside the sidebar.
- Row height 2.75rem minimum (44px touch target); table rows turn into stacked cards below 640px (`.table-cards`).
- Radii: 4px chips, 8px controls, 10px sections, full for pills.

## Components (`frontend/shared/ui`)

`Button`, `Input`, `Label`, `Field`, `Badge`, `Card`, `Skeleton`, `PageHeader`, `EmptyState` (icon, title, one sentence, next action), `StatusDot`, `CopyButton`, `Segmented` (sliding pill; set `--i`/`--n`; animates on every switch), `ThemeSwitcher`, `AuthPageShell` (split layout: brand panel left on `lg+`, form right).

## States every screen has

Loading skeleton shaped like the real content, an empty state with the next action, an inline error with what to do, and cursor pagination ("Next page", "Back to first page") for lists.

## Motion

Only in answer to an action: the segmented pill slides (200ms, `--ease-smooth`), rows tint on hover (120ms, colour only). No entrance animations. `prefers-reduced-motion` turns transitions off.
