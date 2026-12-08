---
name: tanstack-admin
description: |
  The skill for the admin app in `admin/`. Load it whenever you write, change, review or debug code there.
  Signals: a `.ts` or `.tsx` file under `admin/` in the diff, `admin/package.json`, `routeTree.gen.ts`, or a question about TanStack Router or TanStack Query.
  Topics: file-based routes, the session guard, typed search params, loaders with shared query options, query keys, mutations and invalidation, Problem errors in forms, stale-save conflicts, unsaved-changes guards, bulk actions and paging.
---

# TanStack admin

Use this skill for all work in `admin/`, the editor-facing single-page app. It is the admin-side counterpart of [go-expert](../go-expert/SKILL.md). `AGENTS.md` holds the repository rules; if the two disagree, `AGENTS.md` wins.

**References in this skill.** Open the one that matches the code you are touching, and in a review open every one the diff reaches:

- [router.md](references/router.md): route files, the generated tree, guards, search params, loaders, navigation and blocking.
- [query.md](references/query.md): the client defaults, query keys, `queryOptions`, loaders, mutations, invalidation, optimistic updates, paging and retries.
- [patterns.md](references/patterns.md): this repository's patterns with code: the API client, Problem errors in forms, 403 handling, the stale-save conflict, unsaved changes, bulk actions and paged lists.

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
| `typescript` | `^6.0.2` | 6.0.3 |
| `vite` | `^8.3.8` | |

The app is a client-only SPA: no SSR, no server functions. Vite serves it on port 5173 and proxies `/api` to the Go API (`CMS_API_URL`, default `http://localhost:8795`), so the session cookie stays same-origin. `scripts/check.sh` runs the admin type check (`bun run typecheck`) and build.

## Rules

Each rule ends with the reason. Rules marked *(pattern)* describe screens that are not built yet; [patterns.md](references/patterns.md) shows the code.

1. **Routes are files under `admin/src/routes/`, and `routeTree.gen.ts` is generated.** The Vite plugin rewrites it on `bun run dev` or `bun run build`; commit the regenerated file and never edit it by hand, because the next build overwrites your edit.
2. **Call the API through `api()` in `admin/src/api.ts`.** It sends the CSRF header and turns error bodies into `ApiError`; a raw `fetch` gets the session cookie (same-origin is `fetch`'s default) but misses both.
3. **Every request carries `X-CMS-CSRF`.** The API answers 403 to a cookie-authenticated write without it; `api()` adds it, so a new client must too.
4. **Take API types from the generated schema, never write them by hand.** `scripts/gen-api-types.sh` generates `web/src/lib/api/admin-schema.ts` from `api/openapi/admin.json`; run it after any spec change, since `check.sh` fails on a stale file. Import types with `import type { components } from '../../web/src/lib/api/admin-schema'` (the path depends on depth). The hand-written `User` in `api.ts` predates this rule; do not copy it.
5. **Map RFC 9457 Problem responses to the form.** Show `detail` (in `ApiError.message`) in the form's `role="alert"` summary and mark the input named by `errors[0].field` (`ApiError.field`) with `aria-invalid`; the server never sends internal text, so `detail` is safe to show. `login.tsx` is the exception: it marks both inputs on any error, so a failed sign-in never says which of email or password was wrong.
6. **The session guard lives in `beforeLoad` of `routes/_app.tsx`.** Every route under `_app/` is protected by it, so a new screen needs no guard of its own. On 401 it redirects to `/login`. *(pattern)* Pass the current `location.href` as `?redirect=` and have `/login` accept only paths that start with `/` and not `//`, so the editor lands back where they were without opening a redirect to another site.
7. **A 403 refetches the current user.** *(pattern)* An editor whose role was lowered sees stale buttons until the session query reloads; a `QueryCache` and `MutationCache` `onError` that invalidates `['session']` on 403 fixes every screen at once.
8. **List filters, page and `?lang=` are typed search params.** Declare them with `validateSearch` so the URL is shareable, the back button works and `Route.useSearch()` is typed. Invalid input falls back to a default instead of throwing.
9. **Loaders read through the same `queryOptions` the component uses.** A loader calls `context.queryClient.query({ ...opts, staleTime: 'static' })` and the component calls `useSuspenseQuery(opts)`, so both share one cache entry and the screen renders without a loading flash. `ensureQueryData` does the same but is deprecated in Query 5.108; `_app.tsx` still uses it and can move over when it is next touched.
10. **Query keys come from one factory per resource**, shaped `[resource, 'list', filters]` and `[resource, 'detail', id]`, with filters as an object. Invalidation matches by prefix, so a consistent shape is what makes "all entry lists" one call.
11. **A mutation invalidates only the keys it changed.** Write the saved item into its detail key with `setQueryData`, then invalidate that resource's list prefix. A bare `invalidateQueries()` refetches every screen in the cache.
12. **A 409 on an entry save offers reload or overwrite.** *(pattern, needs the entry version from #22)* Two tabs or two editors must not overwrite each other silently, so on a stale save the editor chooses: reload the newer version, or resend with the newest version number.
13. **A form with unsaved changes blocks navigation with `useBlocker`.** Use `withResolver: true` to show the app's own dialog and `enableBeforeUnload` for tab close, so a click on a menu link does not throw away work.
14. **Bulk actions run at most 5 requests at a time and keep failed rows selected.** *(pattern)* Every write opens a transaction and notifies the deploy hook, so firing hundreds at once floods the API and its database pool; a cleared selection hides which rows failed.
15. **Paged lists keep the previous page visible and reset to page 1 when a filter changes.** Use `placeholderData: keepPreviousData` and disable "Next" while `isPlaceholderData`, so the table does not flash empty; a filter change sets `page: 1` in the same navigation, so the editor never lands on an empty page 7.

## Red flags in a review

| Sign | Problem |
| --- | --- |
| A diff edits `routeTree.gen.ts` without a route file change | Hand edit, lost on the next build |
| `fetch('/api/...')` in a component | No CSRF header, no `ApiError` |
| `type Entry = { ... }` written by hand | Drifts from the spec; import from `admin-schema.ts` |
| `useState` for page or filters on a list | Lost on reload and back; use search params |
| A query key built inline in a component | Invalidation misses it; use the key factory |
| `queryClient.invalidateQueries()` with no key | Refetches everything |
| A loader that `await`s a paged list query | Every page change waits for the network, so `keepPreviousData` never shows |
| `navigate({ to: search.redirect })` without a check | Open redirect |
| `Promise.all(selected.map(save))` | Unbounded concurrency |
| ``to={`/entries/${id}`}`` on a `Link` | Skips the route type check; use `params` |
| `as` casts on `useSearch()` or `useParams()` results | Router types are inferred; a cast hides a wrong route definition |

## Verify

Run `bun run typecheck` in `admin/` and then `scripts/check.sh` from the repository root. For a screen change, also check it in the browser with [browser-verification](../browser-verification/SKILL.md).
