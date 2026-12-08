# TanStack Router in the admin app

Versions: `@tanstack/react-router` 1.171.0, `@tanstack/router-core` 1.172.0, `@tanstack/router-plugin` 1.170.1. Code marked *pattern* is not in `admin/src` yet; everything else matches the files as they are.

## Setup as it is

- `admin/vite.config.ts` runs `tanstackRouter({ target: 'react', autoCodeSplitting: true })` before `react()`. The plugin must come first, because it generates `src/routeTree.gen.ts` and splits each route's component into its own chunk.
- `admin/src/main.tsx` creates one `QueryClient`, passes it as router context (`createRouter({ routeTree, context: { queryClient } })`) and registers the router type with `declare module '@tanstack/react-router' { interface Register { router: typeof router } }`. That declaration is what makes every `Link`, `navigate` and `useSearch` in the app type-checked; do not remove it.
- `admin/src/routes/__root.tsx` declares the context type with `createRootRouteWithContext<{ queryClient: QueryClient }>()({ ... })`. Note the two calls: the first takes the type, the second the options.

Router types are inferred. Do not annotate or cast values returned by `useSearch`, `useParams` or `useLoaderData`; if a type looks wrong, the route definition is wrong.

## Route files

| File | Route id | URL |
| --- | --- | --- |
| `routes/__root.tsx` | `__root__` | (every page) |
| `routes/_app.tsx` | `/_app` | none: pathless layout with the session guard and shell |
| `routes/_app/index.tsx` | `/_app/` | `/` |
| `routes/login.tsx` | `/login` | `/login` |
| `routes/reset-password.tsx` | `/reset-password` | `/reset-password` |

A leading `_` makes a pathless layout: it wraps its children without adding a URL segment. A screen that needs a signed-in user goes under `routes/_app/`, for example `routes/_app/entries/index.tsx` for `/entries` and `routes/_app/entries/$id.tsx` for `/entries/:id`. The string passed to `createFileRoute` must match the file path. The plugin writes it and updates it when a file is renamed, so do not edit it by hand.

After adding or moving a route file, run `bun run dev` or `bun run build` in `admin/` so the plugin regenerates `routeTree.gen.ts`, then commit that file with the route.

Keep a route file to the route definition and its components. With `autoCodeSplitting`, the `component` is loaded lazily while `loader`, `beforeLoad` and `validateSearch` stay in the main bundle, so put shared query options and helpers in their own module, not exported from a route file.

## The session guard

`routes/_app.tsx` checks the session before any child route loads:

```tsx
export const Route = createFileRoute('/_app')({
  beforeLoad: async ({ context }) => {
    try {
      await context.queryClient.ensureQueryData(sessionQuery);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) throw redirect({ to: '/login' });
      throw err;
    }
  },
  component: AppShell,
});
```

`beforeLoad` runs before the child loaders, in order from the root down, so no protected loader starts a request for a signed-out user. Any error other than 401 is rethrown and reaches the route's error component. The guard is for navigation only; the Go API checks the session and capability on every request.

### Return to the page after login (pattern)

Pass the current location as a search param and accept only same-origin paths on the way back:

```tsx
// routes/_app.tsx
beforeLoad: async ({ context, location }) => {
  try {
    await context.queryClient.ensureQueryData(sessionQuery);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) {
      throw redirect({ to: '/login', search: { redirect: location.href } });
    }
    throw err;
  }
},
```

```tsx
// routes/login.tsx
// Only same-origin paths: an absolute or protocol-relative URL would be an open redirect.
function safeReturnPath(value: unknown): string | undefined {
  return typeof value === 'string' && value.startsWith('/') && !value.startsWith('//') ? value : undefined;
}

export const Route = createFileRoute('/login')({
  validateSearch: (search: Record<string, unknown>): { redirect?: string } => ({
    redirect: safeReturnPath(search.redirect),
  }),
  component: LoginPage,
});

// in LoginPage
const { redirect } = Route.useSearch();
// after a successful login
void navigate({ to: redirect ?? '/' });
```

Keep `redirect` optional. A required search param would make every existing `redirect({ to: '/login' })` and `navigate({ to: '/login' })` a type error.

## Search params

TanStack Router parses the query string as JSON-like values and runs the route's `validateSearch` on every navigation. The return type becomes the type of `Route.useSearch()` and of the `search` option on every `Link` to that route.

The admin has no schema library, so write the validator as a plain function that never throws and falls back to defaults:

```tsx
type EntrySearch = { page: number; lang?: string };

export const Route = createFileRoute('/_app/entries/')({
  validateSearch: (search: Record<string, unknown>): EntrySearch => {
    const page = Number(search.page);
    return {
      page: Number.isInteger(page) && page > 0 ? page : 1,
      lang: typeof search.lang === 'string' && search.lang !== '' ? search.lang : undefined,
    };
  },
  // ...
});
```

Update search params with a function of the previous value, so other params survive:

```tsx
const navigate = Route.useNavigate();
void navigate({ search: (prev) => ({ ...prev, lang: e.target.value || undefined, page: 1 }) });
```

On a `Link` that keeps the current route, pass `from={Route.fullPath}` with `to="."`; without `from`, TypeScript cannot tell which route's search type `prev` has.

```tsx
<Link from={Route.fullPath} to="." search={(prev) => ({ ...prev, page: prev.page + 1 })}>
  Next
</Link>
```

A child route sees its parent's validated search params. Add `validateSearch` to the parent if a param must be shared, for example a future app-wide `?lang=`.

## Loaders

A loader runs after `beforeLoad`, before the route renders. `beforeLoad` and `loader` are plain functions, not components: they cannot call hooks, so they reach the `QueryClient` through `context`. In this app loaders do not return data for components to read with `useLoaderData`; they warm the Query cache and the component reads the cache (see [query.md](query.md#loaders)).

`loaderDeps` picks which search params the loader depends on. Return only those, never the whole `search` object, or every unrelated param change reruns the loader:

```tsx
loaderDeps: ({ search }) => ({ page: search.page, lang: search.lang }),
loader: ({ context, deps }) => {
  void context.queryClient.query(entryListQuery(deps)).catch(noop);
},
```

Path params arrive typed as `params`:

```tsx
export const Route = createFileRoute('/_app/entries/$id')({
  loader: ({ context, params }) => context.queryClient.query({ ...entryQuery(params.id), staleTime: 'static' }),
  component: EntryPage,
});
```

If the admin ever turns on link preloading (`defaultPreload: 'intent'`), also set `defaultPreloadStaleTime: 0` on `createRouter`. The router otherwise keeps preloaded loader results for 30 seconds and the Query cache stops deciding freshness.

## Errors and not found

A loader or `beforeLoad` that throws renders the nearest `errorComponent`; `throw notFound()` renders the nearest `notFoundComponent`. `throw redirect(...)` is not an error: the router follows it. When retrying after an error, call `router.invalidate()` to rerun the loaders; the error component's `reset()` alone rerenders without fetching again.

## Navigation

- `<Link to="/entries/$id" params={{ id: entry.id }}>` is typed against the route tree; a wrong path or missing param fails the type check. Never build the path with a template string (``to={`/entries/${id}`}``): it bypasses the check and breaks when the route moves.
- `useNavigate()` returns `navigate`, which returns a promise. Prefix calls in event handlers with `void`, as `login.tsx` does.
- Use `Route.useParams()`, `Route.useSearch()` and `Route.useNavigate()` inside a route's own components; they are already narrowed to that route.

### Blocking navigation with unsaved changes

`useBlocker` stops in-app navigation while `shouldBlockFn` returns true. Keep blocking while a save is still pending: if it fails, leaving would lose the edits. A successful save updates the cached entry, so `dirty` turns false and navigation is free again. With `withResolver: true` it returns `status`, `proceed` and `reset`, so the app can show its own dialog instead of `window.confirm`. `enableBeforeUnload` adds the browser's prompt when the tab closes or reloads.

```tsx
const blocker = useBlocker({
  shouldBlockFn: () => dirty,
  enableBeforeUnload: () => dirty,
  withResolver: true,
});

{blocker.status === 'blocked' && (
  <div role="alertdialog" aria-labelledby="leave-title">
    <p id="leave-title">You have unsaved changes. Leave anyway?</p>
    <button type="button" onClick={blocker.proceed}>Leave</button>
    <button type="button" onClick={blocker.reset}>Stay</button>
  </div>
)}
```

