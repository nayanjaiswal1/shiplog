---
name: ui-design
description: Single UI/UX skill for building, reshaping or reviewing any web UI (.tsx/.html/.vue/.svelte, pages, components, dashboards, forms, landing pages, charts). Covers design direction, accessibility, interaction, forms, motion, typography, responsive layout, performance, copy, and a review mode that reports file:line findings. Use for any request to design, build, improve, audit, or fix UI/UX.
---

# UI Design

One skill, three modes. Pick by the request: **Build** (new UI), **Reshape** (change existing UI), **Review** (audit, report only).

## Ground rules

1. **The project's design system wins.** If the repo has tokens, a CLAUDE.md design section, or shared components, use them. Everything below that touches color, font, radius, or spacing is a fallback for projects with no system.
2. Read the surrounding components first. Reuse, don't reimplement.
4. **"Redesign" / "looks simple" means a richer, finished look, not the minimum.** Before writing, open the reference the user names (landing page, login/auth shell, sibling pages) and reuse their layouts and shared components (e.g. `AuthPageShell`, `AuthBrandPanel`, `BrandMark`, `card-interactive`). Never ship the bare-minimum version first; ponytail's "do less" applies to logic, not to visual design.
3. Quality floor on every change, unannounced: responsive from 375px, visible keyboard focus, reduced motion respected, contrast >= 4.5:1, works in light and dark.

## Build / Reshape

### 1. Ground in the subject
Identify the product, its audience, and the page's primary job. If the brief omits them, propose one concrete answer and confirm. Distinctive choices come from the subject's own world, not from a template.

### 2. Plan before code (new pages and reshapes only)
Write a compact plan: 4-6 named hex colors, typefaces and their roles, a layout concept (one sentence plus ASCII wireframe, with alignment), and 2-3 principles. Then check it against the brief: any part you'd produce for any similar page is a default, not a choice. Revise it and say what changed. Skip this for small edits inside an existing system.

### 3. Spend boldness in one place
One memorable element, everything else quiet. Cut decoration that doesn't serve the brief. Remove one accessory before shipping.

### 4. Avoid generated-page tells
Defaults to avoid unless the brief asks:
- Cream background + high-contrast serif + terracotta accent; or near-black + one acid accent.
- Identical rounded cards with the same soft shadow; gradient washes as decoration; one radius on everything.
- Tracked-out ALL-CAPS eyebrow above every heading; `A · B · C` meta strings; `WORD — fragment` labels; `→` on every link; mono face for every small label.
- Accenting one word in a headline; numbered markers (01/02/03) when the content isn't a sequence.
- Fade-and-slide entrances on every section; hover transitions on every card.
- Big-number + label + gradient accent as the default hero. Open with the most characteristic thing in the subject's world.

## Rules (ordered by impact)

### Accessibility (critical)
- Semantic HTML before ARIA. Real `<button>` for actions, `<a>` for navigation, never clickable `div`/`span`.
- Icon-only buttons get `aria-label`; decorative icons `aria-hidden`.
- Every input has an associated label. Images have alt (empty if decorative).
- Heading hierarchy, skip link, landmarks. Anchor offsets for sticky headers.
- Async messages (toasts, validation) in polite live regions.
- Keyboard handlers on every interactive element; tab order matches visual order.
- Color is never the only indicator. Meaningful media has captions/transcripts and keyboard controls.
- Visible focus: `:focus-visible` (and `:focus-within` for compound controls). Never remove an outline without a replacement. Sticky UI must not cover the focused element.

### Touch and interaction (critical)
- Touch targets >= 44x44px. Primary actions use click/tap, never hover-only.
- `touch-action: manipulation`; `overscroll-behavior: contain` in modals/drawers.
- Hover, active and focus states have more contrast than rest. `cursor-pointer` on clickables. Hover must not shift layout.
- Gesture-only actions need a tap or keyboard alternative.
- Destructive actions confirm or offer undo.
- Sparing `autoFocus`; never on mobile.
- Reflect filters, tabs, pagination, open panels in the URL. Use real links so modifier-click works.

### Forms
- Correct `type`, `inputmode`, `name`, and `autocomplete`. Never block paste. Disable spellcheck on emails, codes, usernames.
- Labels are clickable; checkbox/radio label and control share one hit target.
- Submit stays enabled until the request starts, then shows a pending state. Errors inline next to the field; focus the first error on submit.
- Placeholders show an example pattern, ending with an ellipsis.
- Warn before navigating away with unsaved changes.
- Controlled inputs stay cheap per keystroke. `value` needs `onChange`, else `defaultValue`.

### Layout and responsive
- Viewport meta `width=device-width, initial-scale=1`; never disable zoom (`user-scalable=no`, `maximum-scale=1`).
- No horizontal scroll. Body text >= 16px on mobile. Safe-area insets on full-bleed and fixed-bottom UI.
- Prefer flex/grid over JS measurement. Flex/grid children that hold long text need `min-w-0` plus truncate/clamp/break.
- Defined z-index scale, no ad-hoc values. Content never hides behind fixed bars.
- Check 375, 768, 1024, 1440px.
- Handle empty, short, average and very long content.

### Typography
- One or two families; if two, clearly distinct. Set a real type scale with intentional weight and spacing.
- Line length < 80ch (serif can run slightly longer, with a bit more line-height). Body line-height 1.5-1.75.
- Real ellipsis character, curly quotes, non-breaking spaces in units and brand names. Tabular numerals in numeric columns. `text-wrap: balance`/`pretty` on headings.

### Color and theming
- Harmonious palette with named roles. Muted text still >= 4.5:1. Borders visible in both modes.
- `color-scheme: dark` for dark themes; theme-color meta matches background; native selects get explicit colors.
- Glass/transparent surfaces must stay legible in light mode.

### Motion
- Non-user-triggered motion only to draw attention: one orchestrated moment beats scattered effects. Motion that answers an action (open, expand, confirm) is welcome.
- 150-300ms for micro-interactions. Animate `transform` and `opacity` only. Never `transition: all`; list properties. Correct transform origin.
- Interruptible. Respect `prefers-reduced-motion`; stop decorative loops under it. Long autoplay needs pause/stop.
- Loading: skeletons or spinners, and reserve space to avoid content jumping.

### Images, icons, performance
- `width`/`height` on images (no layout shift); lazy-load below the fold, prioritize the hero.
- Consistent SVG icon set at fixed sizes, never emoji as UI icons. Verified brand logos only.
- Muted looping video over animated GIFs. Virtualize lists over ~50 items. Don't read layout during render.
- Preconnect to asset CDNs; preload critical fonts with `font-display: swap`.

### Charts and data
- Match chart type to the data question. Accessible palette that isn't color-only. Offer a table alternative. Label directly where possible.

### i18n and hydration
- `Intl.DateTimeFormat` / `Intl.NumberFormat`, not hardcoded formats. Language from browser settings, not IP. Brand names and code tokens marked non-translatable.
- Guard date/time rendering against server/client mismatch; `suppressHydrationWarning` only when justified.

### Copy
- Words exist to make the UI easier to use. Name things by what users understand ("notifications", not "webhook config"). Plain, specific, active voice.
- Buttons say exactly what happens ("Save API key", not "Continue"); an action keeps the same name through the whole flow ("Publish" then "Published").
- Errors say what went wrong and how to fix it; no apology, no vagueness. Empty states point to the next action.
- Match the project's existing casing; default to sentence case. Numerals for counts.

## Review mode

Read the files given (or the current diff). Check against every rule above. Report only, no edits unless asked. Format, one line each, grouped by file, most severe first:

```
path/file.tsx:42 - [a11y] clickable div, use <button>
```

Flag these anti-patterns on sight: disabled zoom, blocked paste, `transition: all`, removed outline, navigation via click handler instead of a link, clickable `div`/`span`, images without dimensions, unvirtualized huge lists, unlabeled inputs or icon buttons, hardcoded date/number formats, unjustified `autoFocus`, animated GIFs, gesture-only actions. If nothing is wrong, say so.

## Pre-delivery checklist

- [ ] Uses the project's tokens and shared components
- [ ] Keyboard-only pass works; focus visible; labels and alt present
- [ ] 375px and 1440px have no horizontal scroll or clipped text
- [ ] Light and dark both checked; contrast >= 4.5:1
- [ ] Hover/focus/disabled/loading/empty/error states all exist
- [ ] Motion limited, reduced-motion honored
- [ ] No generated-page tells; one memorable element
