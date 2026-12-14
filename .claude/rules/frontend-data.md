---
paths:
  - "frontend/app/**"
  - "frontend/lib/**"
  - "frontend/components/**/*.tsx"
  - "frontend/shared/**"
---

## Data & Mutations

Fetch in Server Components, pass props. No `useEffect` fetching. Loading/error: `loading.tsx` with a hand-authored `<Skeleton>` shaped like the page, `error.tsx` (client) for thrown errors, `notFound()` for 404s.

`frontend/shared/api/server.ts` (never raw `fetch()` with hand-built auth headers):
- `apiGet<T>(path)`: throws to `error.tsx`; 401 redirects to `/login`, 404 calls `notFound()`
- `apiTry<T>(path)`: returns `ActionResult<T>`; use when a 4xx is an expected state the page shows (e.g. 422 on Compare)
- `apiAction<T>(method, path, payload?)`: returns `ActionResult<T>`, never throws
- `authPost(path, payload?)`: auth endpoints only; forwards `Set-Cookie`

Mutations are server actions in `frontend/app/(app)/actions.ts` (and `app/login/actions.ts`): validate the slug/id, call `apiAction`, `revalidatePath` on success, return `ActionResult`. Client forms call them from a react-hook-form + zod `onSubmit`; field errors go back through `form.setError`, other errors to a Sonner toast.

Never `export type { ActionResult }` from a `"use server"` file. Import it from `@/shared/api/server`.

`frontend/shared/**` must not import from `@/app`, `@/components` or `@/lib` (lint-enforced): it is the part that will move into a library shared with MindForge.
