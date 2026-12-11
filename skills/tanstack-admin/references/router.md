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
      await context.queryClient.query({ ...sessionQuery, staleTime: 'static' });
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

The guard passes the current page to `/login` as `?redirect=`, and `/login` sends the editor back there after signing in. The value comes from the URL, so anyone can craft a link with their own `redirect`. A check that only tests for a leading `/` and no leading `//` is not enough: browsers read `\` as `/` and drop tabs and newlines, so `/\evil.example` opens `evil.example`. Resolve the value against a probe origin instead and keep it only if it stays there:

```ts
// src/return-path.ts
export const DEFAULT_RETURN_PATH = '/';

// Never resolves to a real host, so any URL that leaves it was an absolute or protocol-relative link.
const PROBE_ORIGIN = 'https://return-path.invalid';

export function safeReturnPath(value: unknown): string {
  if (typeof value !== 'string' || !value.startsWith('/') || value.startsWith('//')) return DEFAULT_RETURN_PATH;
  // Browsers read "\" as "/" and drop tabs and newlines, so "/\evil.example" opens another host.
  if (value.includes('\\') || /[\u0000-\u001f\u007f]/.test(value)) return DEFAULT_RETURN_PATH;
  let url: URL;
  try {
    url = new URL(value, PROBE_ORIGIN);
  } catch {
    return DEFAULT_RETURN_PATH;
  }
  if (url.origin !== PROBE_ORIGIN) return DEFAULT_RETURN_PATH;
  // Dot segments can leave a protocol-relative path: "/.//evil.example" becomes "//evil.example".
  if (url.pathname.startsWith('//') || url.pathname === '/login') return DEFAULT_RETURN_PATH;
  return `${url.pathname}${url.search}${url.hash}`;
}

export function loginSearch(href: string): { redirect?: string } {
  const path = safeReturnPath(href);
  return path === DEFAULT_RETURN_PATH ? {} : { redirect: path };
}
```

| Input | Why it is rejected |
| --- | --- |
| `https://evil.example` | Does not start with `/` |
| `//evil.example` | Protocol-relative: the browser keeps the scheme and changes the host |
| `/\evil.example` | Backslash: the URL parser reads it as `//evil.example` |
| `/` + tab + `/evil.example` | Control character: the parser drops the tab and gets `//evil.example` |
| `/.//evil.example`, `/%2e//evil.example` | Dot segments resolve to the pathname `//evil.example` |
| `/login?redirect=/entries` | The login page itself: signing in would land on the form again |
| `42`, missing | Not a string |

Each rejected input falls back to `/`. `loginSearch` leaves `?redirect` out for `/`, so the plain login URL stays `/login`.

```tsx
// routes/_app.tsx
beforeLoad: async ({ context, location }) => {
  const user = await context.queryClient.query({ ...sessionQuery, staleTime: 'static' });
  if (!user) throw redirect({ to: '/login', search: loginSearch(location.href) });
},
```

This guard assumes the session query returns `null` on 401 instead of throwing; [patterns.md](patterns.md#session-expiry-and-sign-out-pattern) shows that change and the shell that handles a session ending while the editor works.

```tsx
// routes/login.tsx
const LoginSearch = z.object({
  redirect: z.string().optional().catch(undefined).transform((r) => (r === undefined ? undefined : safeReturnPath(r))),
});

export const Route = createFileRoute('/login')({
  validateSearch: LoginSearch,
  component: LoginPage,
});

// in LoginPage
const { redirect } = Route.useSearch();
// after a successful login
void navigate({ href: redirect ?? '/' });
```

Use `href`, not `to`: `to` is typed against the route tree, and a return path is any string. Keep `redirect` optional. A required search param would make every existing `redirect({ to: '/login' })` and `navigate({ to: '/login' })` a type error. `safeReturnPath` runs again in `validateSearch` because the login URL can be typed or shared directly, not only built by the guard; a non-string `redirect` (`?redirect=42`) is caught to `undefined` and lands on `/`.

## Search params

TanStack Router parses the query string as JSON-like values and runs the route's `validateSearch` on every navigation.

Declare the params as a zod schema and pass it straight to `validateSearch`. Zod 4 implements Standard Schema, so the router takes the schema itself (no `@tanstack/zod-adapter`), infers `Route.useSearch()` from its output and the `search` option of every `Link` from its input:

```tsx
import { z } from 'zod';

const EntrySearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
  lang: z.string().min(1).optional().catch(undefined),
});

export const Route = createFileRoute('/_app/entries/')({
  validateSearch: EntrySearch,
  // ...
});
```

- **`.catch()` on every field, not on the object.** A bad value then falls back for that field alone: `?page=abc&lang=fr` keeps `lang`. A `.catch()` on the whole object, or a schema that throws, resets every param or shows the route's error screen for a typo in a shared link.
- **`.default()` before `.catch()` on a required field.** The default makes the field optional in the schema's input type, so `<Link to="/entries">` and `navigate({ to: '/entries' })` compile without a `search`; `.catch()` alone keeps the field required there.
- **Optional fields catch to `undefined`**, so a bad `?lang=` drops the filter instead of failing.
- **Use `z.number()`, not `z.coerce.number()`.** The router has already parsed `?page=2` into the number `2`; coercion adds nothing and lets `?page=true` through as page 1.
- Keep the schema next to the route, outside the component. It runs on every navigation, and `validateSearch` stays in the main bundle with the route (see [Route files](#route-files)).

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

## Pending views

A blocking loader (a detail screen) keeps the old page on screen while it runs. After `pendingMs` (router default 1000 ms) the router shows the route's `pendingComponent` instead, and keeps it for at least `pendingMinMs` (default 500 ms) so it does not flash. Set a lower `pendingMs` on a screen whose loader is often slow, so the click gets an answer sooner:

```tsx
export const Route = createFileRoute('/_app/entries/$id')({
  loader: ({ context, params }) => context.queryClient.query({ ...entryQuery(params.id), staleTime: 'static' }),
  codeSplitGroupings: [['component', 'pendingComponent']],
  pendingMs: 150,
  pendingComponent: () => <p aria-busy="true">Loading entry…</p>,
  component: EntryPage,
});
```

With `autoCodeSplitting`, the plugin's default already moves `pendingComponent` out of the entry bundle, into a chunk of its own. `codeSplitGroupings` puts it in the same chunk as `component`, so one request brings both; the router needs the component chunk for that navigation anyway. A route without a `pendingComponent` shows the router's default pending view, which is empty.

## Errors and not found

A loader or `beforeLoad` that throws renders the nearest `errorComponent`; `throw notFound()` renders the nearest `notFoundComponent`. `throw redirect(...)` is not an error: the router follows it. *(pattern)* Give the router one `defaultErrorComponent`, so a failing screen shows a message and a retry instead of a blank page:

```tsx
// src/route-error.tsx
export function RouteError({ error, reset }: ErrorComponentProps) {
  const router = useRouter();
  const stale = isStaleChunkError(error);

  useEffect(() => {
    if (stale) reloadForStaleChunk();
  }, [stale]);

  function retry() {
    // A failed import stays failed for the life of the page; only a reload fetches it again.
    if (stale) return window.location.reload();
    void router.invalidate().finally(reset);
  }

  return (
    <div role="alert" className="route-error">
      <p>{error instanceof ApiError ? error.message : 'This page could not be loaded.'}</p>
      <button type="button" onClick={retry}>
        Try again
      </button>
    </div>
  );
}

// src/main.tsx
const router = createRouter({ routeTree, context: { queryClient }, defaultErrorComponent: RouteError });
```

`router.invalidate()` reruns the loaders; `reset()` alone rerenders the route without fetching again, so it would show the same error. Reset only after `invalidate()` settles, so the retry renders the new loader result. Show `ApiError.message` (the Problem `detail`, safe by design), and a fixed sentence for anything else, because a JavaScript error message can carry internal detail.

### Stale chunks after a deploy (pattern)

`autoCodeSplitting` gives every route component a hashed chunk file. A deploy replaces those files, so a tab opened before the deploy fails the next time it loads a route it has not visited. Vite fires `vite:preloadError` on `window` when that happens; reload once onto the new build:

```ts
// src/stale-chunk.ts
const KEY = 'cms.chunkReloadAt';
const COOLDOWN_MS = 30_000;

// Chrome, Firefox and Safari word a failed dynamic import differently.
const CHUNK_ERROR =
  /Failed to fetch dynamically imported module|error loading dynamically imported module|Importing a module script failed|Unable to preload CSS/i;

export function isStaleChunkError(error: unknown): boolean {
  return error instanceof Error && CHUNK_ERROR.test(error.message);
}

// At most one reload per cooldown, so a real outage shows the error instead of reloading forever.
export function reloadForStaleChunk(): boolean {
  const now = Date.now();
  try {
    const last = Number(sessionStorage.getItem(KEY));
    if (last && now - last < COOLDOWN_MS) return false;
    sessionStorage.setItem(KEY, String(now));
  } catch {
    // Storage blocked: reload anyway; the cooldown cannot be kept.
  }
  window.location.reload();
  return true;
}

export function installStaleChunkReload() {
  window.addEventListener('vite:preloadError', (event) => {
    if (reloadForStaleChunk()) event.preventDefault();
  });
}
```

Call `installStaleChunkReload()` in `main.tsx` before `createRoot`. The time of the last reload lives in `sessionStorage` because a reload clears every variable; without it, a chunk that is missing for another reason (the server is down) would reload the page in a loop. `preventDefault()` stops Vite from throwing the error after a reload has started. When the cooldown blocks a reload, the error reaches `RouteError`, which says so and offers a manual reload. Unsaved form edits are lost on reload, which is why the unsaved-changes blocker also sets `enableBeforeUnload`.

## Navigation

- `<Link to="/entries/$id" params={{ id: entry.id }}>` is typed against the route tree; a wrong path or missing param fails the type check. Never build the path with a template string (``to={`/entries/${id}`}``): it bypasses the check and breaks when the route moves.
- `useNavigate()` returns `navigate`, which returns a promise. Prefix calls in event handlers with `void`, as `login.tsx` does.
- Use `Route.useParams()`, `Route.useSearch()` and `Route.useNavigate()` inside a route's own components; they are already narrowed to that route.

### Blocking navigation with unsaved changes

`useBlocker` stops in-app navigation while `shouldBlockFn` returns true. Keep blocking while a save is still pending: if it fails, leaving would lose the edits. A successful save updates the cached entry, so `dirty` turns false and navigation is free again. Block only when the pathname changes: `shouldBlockFn` gets the `current` and `next` locations, and a `?lang=` switch or a filter change keeps the editor on the same form, so asking would only get in the way. With `withResolver: true` it returns `status`, `proceed` and `reset`, so the app can show its own dialog instead of `window.confirm`. `enableBeforeUnload` adds the browser's prompt when the tab closes or reloads.

```tsx
const blocker = useBlocker({
  shouldBlockFn: ({ current, next }) => dirty && next.pathname !== current.pathname,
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

If a search param does change what the form edits (for example a future `?section=` that swaps one settings form for another), compare that param too, not only the pathname.
