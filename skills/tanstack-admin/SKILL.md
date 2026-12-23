---
name: tanstack-admin
description: >-
  The skill for the admin app in `admin/`. Load it whenever you write, change, review or debug code
  there. Signals: a `.ts` or `.tsx` file under `admin/` in the diff, `admin/package.json`,
  `routeTree.gen.ts`, or a question about TanStack Router or TanStack Query. Topics: file-based
  routes, the session guard and return path, session expiry, route errors and stale chunks, pending
  views, typed search params with zod, loaders with shared query options, query keys, mutations and
  invalidation, write error toasts, optimistic edits, react-hook-form and zod forms, Problem errors in
  forms, stale-save conflicts, autosave, unsaved-changes guards, bulk actions and paging. Do NOT use
  for public Astro site work (building-cms-site), Go API work (go-expert), or rendered browser
  verification without code changes (browser-verification, or verify-sill for a mapped admin screen).
---

# TanStack admin

Use this skill for all work in `admin/`, the editor-facing single-page app. It is the admin-side counterpart of [go-expert](../go-expert/SKILL.md). `AGENTS.md` holds the repository rules; if the two disagree, `AGENTS.md` wins.

**References in this skill.** Open the one that matches the code you are touching, and in a review open every one the diff reaches:

- [router.md](references/router.md): route files, the generated tree, guards and the return path, search params, loaders, pending views, errors and stale chunks, navigation and blocking.
- [query.md](references/query.md): the client setup (retries, 401 and 403, write error toasts), query keys, `queryOptions`, loaders, mutations, invalidation, optimistic updates and paging.
- [patterns.md](references/patterns.md): this repository's patterns with code: the API client, session expiry and sign-out, forms with react-hook-form and zod, Problem errors in forms, the stale-save conflict and autosave, unsaved changes, bulk actions and paged lists.

**Skills to load with this one.**

| Skill | When |
| --- | --- |
| [browser-verification](../browser-verification/SKILL.md) | Checking a screen in a real browser |
| [go-expert](../go-expert/SKILL.md) | The change also touches the Go API or `api/openapi/admin.json` |
| [writing-comments](../writing-comments/SKILL.md) | Any comment you add or edit |
| [reviewing-changes](../reviewing-changes/SKILL.md) | Reviewing a branch or pull request |

## Stack

From `admin/package.json` and the versions installed by `bun install --frozen-lockfile` on 2026-12-08:

| Package | Range | Installed |
| --- | --- | --- |
| `@tanstack/react-router` | `^1.170.46` | 1.171.0 (`router-core` 1.172.0) |
| `@tanstack/router-plugin` | `^1.169.0` | 1.170.1 |
| `@tanstack/react-query` | `^5.107.1` | 5.108.6 |
| `react`, `react-dom` | `^19.3.1` | 19.3.1 |
| `react-hook-form` | `^7.92.0` | 7.93.0 |
| `@hookform/resolvers` | `^7.0.12` | 7.0.12 |
| `zod` | `^4.6.7` | 4.6.7 |
| `typescript` | `^6.0.2` | 6.0.3 |
| `vite` | `^8.3.8` | |

The app is a client-only SPA: no SSR, no server functions. Vite serves it on port 5173 and proxies `/api` to the Go API (`CMS_API_URL`, default `http://localhost:8795`), so the session cookie stays same-origin. `scripts/check.sh` runs the admin type check (`bun run typecheck`) and build.

## Rules

Each rule ends with the reason. Rules marked *(pattern)* describe screens that are not built yet; [patterns.md](references/patterns.md) shows the code.

1. **Routes are files under `admin/src/routes/`, and `routeTree.gen.ts` is generated.** The Vite plugin rewrites it on `bun run dev` or `bun run build`; commit the regenerated file and never edit it by hand, because the next build overwrites your edit.
2. **Call the API through `api()` in `admin/src/api.ts`.** It sends the CSRF header and turns error bodies into `ApiError`; a raw `fetch` gets the session cookie (same-origin is `fetch`'s default) but misses both.
3. **Every request carries `X-CMS-CSRF`.** The API answers 403 to a cookie-authenticated write without it; `api()` adds it, so a new client must too.
4. **Take API types from the generated schema, never write them by hand.** `scripts/gen-api-types.sh` generates `web/src/lib/api/admin-schema.ts` from `api/openapi/admin.json`; run it after any spec change, since `check.sh` fails on a stale file. Import types with `import type { components } from '../../web/src/lib/api/admin-schema'` (the path depends on depth). The hand-written `User` in `api.ts` predates this rule; do not copy it.
5. **Forms are `react-hook-form` with a zod schema through `zodResolver`, and the type is `z.infer` of the schema.** One schema gives the validation and the type, so they cannot drift, and `handleSubmit` focuses the first invalid field; `useState` per field with hand-written checks gets neither. The schema copies the request body's limits from `api/openapi/admin.json` and nothing stricter, since a rule the server lacks blocks input it accepts. See [patterns.md](references/patterns.md#forms-react-hook-form-and-zod-exists-in-logintsx-and-form-errorsts).
6. **Map RFC 9457 Problem responses to the form with `applyServerErrors`** from `admin/src/form-errors.ts`. It puts every `errors[]` entry on its field, focuses the first, and sends `detail` (in `ApiError.message`) to `root.server` for the `role="alert"` summary when an entry has no field on the form; the server never sends internal text, so `detail` is safe to show. `login.tsx` is the exception: it marks both inputs on any server error, so a failed sign-in never says which of email or password was wrong.
7. **The session guard lives in `beforeLoad` of `routes/_app.tsx`.** Every route under `_app/` is protected by it, so a new screen needs no guard of its own. On 401 `requireSession` redirects to `/login` with the current page as `?redirect=`, checked by `safeReturnPath` in `src/return-path.ts`, which resolves it against a probe origin; a prefix check on `/` and `//` lets `/\evil.example` through, and browsers open that as another host. See [router.md](references/router.md#return-to-the-page-after-login).
8. **A 401 or 403 anywhere refetches the session, and a session that ends sends the editor to `/login`.** `createQueryClient` in `src/query-client.ts` does this today: when the refetched session answers 401, `leaveExpiredSession` goes to `/login` with a return path through the unsaved-changes guard and keeps the cached user until the page is `/login`, so "Stay" keeps the text while the editor signs in from another tab; the session never refetches because of its own error. *(pattern)* The session query returns `null` on 401 and the shell watches it; built that way, the shell must keep the screen mounted until the navigation leaves `_app`, or the screen's `useBlocker` unmounts before it can ask and the text is lost. Either way a session that expires mid-edit ends on the login page instead of a broken screen, and a lowered role reaches every screen. See [patterns.md](references/patterns.md#session-expiry-and-sign-out-pattern).
9. **List filters, page and `?lang=` are typed search params.** Declare them as a zod schema passed to `validateSearch`, so the URL is shareable, the back button works and `Route.useSearch()` is typed. Give every field its own `.catch()` (and `.default()` before it on a required field), so one bad param falls back alone instead of resetting the others or throwing; see [router.md](references/router.md#search-params).
10. **Loaders read through the same `queryOptions` the component uses.** A loader calls `context.queryClient.query({ ...opts, staleTime: 'static' })` and the component calls `useSuspenseQuery(opts)`, so both share one cache entry and the screen renders without a loading flash. `ensureQueryData` does the same but is deprecated in Query 5.108; `requireSession` in `src/auth.ts`, the guard `_app.tsx` calls, still uses it and can move over when it is next touched.
11. **Query keys come from one factory per resource**, shaped `[resource, 'list', filters]` and `[resource, 'detail', id]`, with filters as an object. Invalidation matches by prefix, so a consistent shape is what makes "all entry lists" one call.
12. **A mutation invalidates only the keys it changed.** Write the saved item into its detail key with `setQueryData`, then invalidate that resource's list prefix. A bare `invalidateQueries()` refetches every screen in the cache.
13. **A 409 on an entry save offers reload or overwrite.** *(pattern, needs the entry version from #22)* Two tabs or two editors must not overwrite each other silently, so on a stale save the editor chooses: reload the newer version, or resend with the newest version number.
14. **A form with unsaved changes blocks navigation with `useBlocker`.** Use `withResolver: true` to show the app's own dialog and `enableBeforeUnload` for tab close, so a click on a menu link does not throw away work. Block only when `next.pathname` differs from `current.pathname`, so a `?lang=` or filter change does not ask.
15. **Bulk actions run at most 5 requests at a time and keep failed rows selected.** *(pattern)* Every write opens a transaction and notifies the deploy hook, so firing hundreds at once floods the API and its database pool; a cleared selection hides which rows failed.
16. **Paged lists keep the previous page visible and reset to page 1 when a filter changes.** Use `placeholderData: keepPreviousData` and disable "Next" while `isPlaceholderData`, so the table does not flash empty; a filter change sets `page: 1` in the same navigation, so the editor never lands on an empty page 7.
17. **Failed writes show one toast from the `MutationCache`.** Put the handler on `MutationCache`, not `defaultOptions.mutations.onError`, because a mutation with its own `onError` replaces the default; a form that shows the error itself opts out with `meta: { errorToast: false }`. See [query.md](references/query.md#the-client-setup).
18. **Route errors get one `defaultErrorComponent`, and a stale chunk reloads the page once.** `RouteError` in `src/route-error.tsx` shows the message and a Retry button; `src/stale-chunk.ts` reloads on `vite:preloadError` at most once per 30 seconds. With `autoCodeSplitting`, a tab opened before a deploy asks for chunks that no longer exist; see [router.md](references/router.md#errors-and-not-found).

## Red flags in a review

| Sign | Problem |
| --- | --- |
| A diff edits `routeTree.gen.ts` without a route file change | Hand edit, lost on the next build |
| `fetch('/api/...')` in a component | No CSRF header, no `ApiError` |
| `type Entry = { ... }` written by hand | Drifts from the spec; import from `admin-schema.ts` |
| `useState` for page or filters on a list | Lost on reload and back; use search params |
| `useState` per form field, or a hand-written `validate()` | Use `useForm` with `zodResolver` |
| `type FormValues = { ... }` next to a zod schema | Drifts from the schema; use `z.infer` |
| `validateSearch` as a hand-written function, or `.catch()` on the whole search object | One bad param resets the others; use per-field `.catch()` |
| `z.coerce.number()` in a search schema | The router already parsed numbers; coercion lets `?page=true` through |
| Only `errors[0]` of a Problem shown | The editor fixes one field per round trip; use `applyServerErrors` |
| A query key built inline in a component | Invalidation misses it; use the key factory |
| `queryClient.invalidateQueries()` with no key | Refetches everything |
| A loader that `await`s a paged list query | Every page change waits for the network, so `keepPreviousData` never shows |
| `navigate({ to: search.redirect })` without a check, or a check that only tests `startsWith('/')` | Open redirect (`/\evil.example`) |
| `defaultOptions.mutations.onError` for app-wide error handling | Replaced by any mutation that sets its own `onError` |
| `queryClient.setQueryData(listKey, (old) => [...old, created])` | The list's order, filters and page size live on the server; invalidate instead |
| `Promise.all(selected.map(save))` | Unbounded concurrency |
| ``to={`/entries/${id}`}`` on a `Link` | Skips the route type check; use `params` |
| `as` casts on `useSearch()` or `useParams()` results | Router types are inferred; a cast hides a wrong route definition |

## Verify

Run `bun run typecheck` and `bun test` in `admin/`, then `scripts/check.sh` from the repository root. `check.sh` runs `scripts/react-doctor.sh`, which fails on React Doctor errors (a ref written during render, for one) new against `origin/main`; run it alone for a faster loop. For a screen change, also check it in the browser with [browser-verification](../browser-verification/SKILL.md).

## Screenshots

A pull request that changes `admin/` shows each affected screen at desktop (1440×900) and mobile (390×844) size in its body, so a reviewer sees the result without running the stack. Show a changed screen before and after, and a new screen after only. Keep the viewport and content the same in each pair, give every image alt text that says what it shows, and put extra states (an error, an empty list, a long title) in a collapsed `<details>` block.

When a screen has a Claude design, the pull request shows the design screenshot on the left and the built screen on the right, at the same size, in light and in dark mode when the design has both.

`scripts/pr-screenshots.sh <pr-number> <list-file>` captures the pages, signs in to a local admin for screens behind the login, publishes the images to the `pr-screenshots` branch and prints the Markdown tables to paste. Its header describes the list file. For before images, run it on `main` with names ending in `-before`. Add `--color-scheme dark` for the dark set. For a screen with a design, put `design=<file-or-url>` after the URL in its row and the script prints a two-column Claude design | Built table. The script works from a copy outside `scripts/`, as long as you run it inside the checkout. The branch is public and keeps every image, so capture only local seed content signed in as a local account, never real content or a real admin.
