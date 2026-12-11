# TanStack Query in the admin app

Version: `@tanstack/react-query` 5.108.6. API details were checked against the TanStack Query v5 docs (via Context7) and the type declarations installed in `admin/node_modules/@tanstack/query-core`. Code marked *pattern* is not in `admin/src` yet; [patterns.md](patterns.md) puts the pieces together. The client setup below is built, in `admin/src/query-client.ts`.

## The client

`admin/src/main.tsx` creates one `QueryClient` with `createQueryClient()` from `src/query-client.ts` and hands it to both `QueryClientProvider` and the router context, so loaders and components share one cache. On logout, `_app.tsx` calls `queryClient.clear()` so the next user never sees the previous user's data.

Defaults that matter here: queries retry network errors and 5xx twice and never retry a 4xx (the client's [retry rule](#retry-rules)), a query is stale as soon as it loads (`staleTime: 0`, Query's default), and stale queries refetch on window focus and reconnect. `sessionQuery` overrides two of them: `retry: false`, because a 401 will not fix itself, and `staleTime: 60_000`. Its window-focus refetch is also how an expired session is noticed when the editor comes back to the tab.

### Retry rules

Retrying a 4xx wastes three round trips before the editor sees the error: the request is wrong, or the user lacks access. `retry` takes a function of the failure count and the error:

```ts
defaultOptions: {
  queries: {
    retry: (failureCount, error) =>
      !(error instanceof ApiError && error.status < 500) && failureCount < 2,
  },
},
```

This retries network errors and 5xx twice and never retries a 4xx. Mutations do not retry by default; leave it that way, since a write that timed out may have succeeded.

### The client setup

One `createQueryClient()` in `src/query-client.ts` holds the retry rule, the session recheck and the write error toast, and `main.tsx` calls it instead of `new QueryClient()`. Errors from every query and mutation pass through the cache's `onError`, so one handler covers the whole app:

```ts
import { hashKey, type Mutation, MutationCache, type Query, QueryCache, QueryClient } from '@tanstack/react-query';
import { ApiError, errorText, sessionQuery } from './api';
import { showToast } from './toast';

declare module '@tanstack/react-query' {
  interface Register {
    mutationMeta: {
      // false: the mutation shows its own error, as a form's role="alert" summary does.
      errorToast?: false;
      errorMessage?: string | ((error: Error) => string);
    };
  }
}

// onSignedOut runs when the session ends while the editor is signed in.
export function createQueryClient(onSignedOut: () => void = () => {}) {
  const queryClient: QueryClient = new QueryClient({
    queryCache: new QueryCache({ onError: recheckSession }),
    mutationCache: new MutationCache({ onError: onMutationError }),
    defaultOptions: {
      queries: {
        retry: (failureCount, error) => !(error instanceof ApiError && error.status < 500) && failureCount < 2,
      },
    },
  });

  function recheckSession(error: Error, query?: Query<unknown, unknown, unknown>) {
    // The session's own failure must not refetch it again: that loops. A 401
    // with a user still cached means the session ended under the shell; on the
    // first load there is no user and the guard redirects.
    if (query?.queryHash === hashKey(sessionQuery.queryKey)) {
      if (error instanceof ApiError && error.status === 401 && query.state.data !== undefined) onSignedOut();
      return;
    }
    if (!(error instanceof ApiError) || (error.status !== 401 && error.status !== 403)) return;
    // A window focus refetches every query on screen and each 401 lands here:
    // join a session fetch already running instead of restarting it, and skip
    // a 401 once the session itself answered 401. After "Stay" on the unsaved
    // changes dialog, another query's 401 no longer asks.
    const session = queryClient.getQueryState(sessionQuery.queryKey);
    if (error.status === 401 && session?.error instanceof ApiError && session.error.status === 401) return;
    void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey, exact: true }, { cancelRefetch: false });
  }

  function onMutationError(error: Error, _variables: unknown, _result: unknown, mutation: Mutation<unknown, unknown, unknown>) {
    recheckSession(error);
    if (mutation.meta?.errorToast === false || error.name === 'AbortError') return;
    if (error instanceof ApiError && error.status === 401) return;
    const message = mutation.meta?.errorMessage;
    showToast(typeof message === 'function' ? message(error) : (message ?? writeErrorText(error)));
  }

  return queryClient;
}

function writeErrorText(error: Error): string {
  return error instanceof ApiError && error.status >= 500 ? 'The server could not save the change. Try again.' : errorText(error);
}
```

- **401 and 403 recheck the session.** The shell reads the user with `useSuspenseQuery(sessionQuery)`, so a refetched role reaches every screen that checks it. When the refetched session answers 401 while a user is still cached, `onSignedOut` runs: `main.tsx` passes `leaveExpiredSession` from `src/auth.ts`, which shows a toast and goes to `/login` with the current page as the return path, through the unsaved-changes guard, and drops the cached user only once the page is `/login` ([patterns.md](patterns.md#session-expiry-and-sign-out-pattern)). Another query's 401 joins a session fetch already running (`cancelRefetch: false`) and is skipped once the session itself answered 401, so a window focus that refetches every query on screen sends one `/session`, and after "Stay" another query's 401 no longer asks. The session query's own errors never invalidate it again, or a 401 would refetch it in a tight loop. A 401 on the first load (no cached user) is left to the guard.
- **The toast handler sits on `MutationCache`, not on `defaultOptions.mutations.onError`.** Query merges default options under the mutation's own, so a mutation that sets `onError` (to roll back an optimistic edit, say) replaces the default and its failure would show nothing. Cache callbacks run first and always, and the mutation's own `onError` runs after.
- **`meta` is typed through `Register`.** The `declare module` block makes `meta: { errorToast: false }` and `errorMessage` checked on every `useMutation`, so a misspelled key is a type error, not a toast that silently still shows.
- **Which writes opt out.** A form that shows the Problem in its own `role="alert"` summary sets `meta: { errorToast: false }`, otherwise the editor sees the same error twice; `login.tsx` must opt out too, or a wrong password also raises a toast. Background writes whose failure is shown another way (a rolled-back toggle) opt out the same way.
- **What the toast says.** A 4xx shows the Problem `detail`, which says what the editor can fix. A 5xx shows a fixed sentence, because the editor cannot fix it and a retry is the only advice. A mutation can replace the text with `meta.errorMessage`, a fixed string or a function of the error. A cancelled request (`AbortError`) shows nothing, and neither does a 401, because the session recheck is already moving to `/login`.
- **One toast per message.** `showToast` drops a message that is already showing, so a bulk action whose ten writes fail the same way shows one toast. The toast module is a few lines with no library:

```tsx
// src/toast.tsx
import { useSyncExternalStore } from 'react';

let messages: string[] = [];
const listeners = new Set<() => void>();

function emit(next: string[]) {
  messages = next;
  for (const listener of listeners) listener();
}

// The message is its own id, so ten failed rows of a bulk action show one toast.
export function showToast(message: string) {
  if (!messages.includes(message)) emit([...messages, message]);
}

export function Toasts() {
  const list = useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => messages,
  );
  return (
    <div role="status" className="toasts">
      {list.map((message) => (
        <p key={message}>
          {message}
          <button type="button" onClick={() => emit(messages.filter((m) => m !== message))}>
            Dismiss
          </button>
        </p>
      ))}
    </div>
  );
}
```

Render `<Toasts />` once, next to `<RouterProvider>` in `main.tsx`. The `role="status"` region is in the page from the start, so screen readers announce each message as it is added.

## Query keys

One key factory per resource, in a module next to the resource's API calls (not in a route file):

```ts
export type EntryListFilters = { page: number; lang?: string };

export const entryKeys = {
  all: ['entries'] as const,
  lists: () => [...entryKeys.all, 'list'] as const,
  list: (filters: EntryListFilters) => [...entryKeys.lists(), filters] as const,
  detail: (id: string) => [...entryKeys.all, 'detail', id] as const,
};
```

- The first element is the resource name in the API path (`entries`, `media`, `terms`, `menus`, `redirects`, `users`, `tokens`, `webhooks`, `settings`). The current user is `['session']`, already defined as `sessionQuery` in `api.ts`.
- Everything the `queryFn` reads goes in the key. Filters go in as one object; Query hashes objects by value, so key order inside it does not matter.
- `invalidateQueries({ queryKey })` matches by prefix: `entryKeys.lists()` hits every page and filter of the entries list, `entryKeys.all` hits lists and details. Add `exact: true` to hit one key only.

## queryOptions

Wrap each query in `queryOptions` so the key, the fetcher and the data type travel together. Loaders, components and `setQueryData` all take the same object, and the `queryKey` it returns carries the data type: `queryClient.getQueryData(entryQuery(id).queryKey)` is typed as `Entry | undefined`, while the plain `entryKeys.detail(id)` gives `unknown`. Use the factory keys for invalidation and the `queryOptions` key for reading and writing cache data.

```ts
export const entryListQuery = (filters: EntryListFilters) =>
  queryOptions({
    queryKey: entryKeys.list(filters),
    queryFn: ({ signal }) => {
      const q = new URLSearchParams({ limit: String(PAGE_SIZE), offset: String((filters.page - 1) * PAGE_SIZE) });
      if (filters.lang) q.set('lang', filters.lang);
      return api<{ data: Entry[] }>(`/entries?${q}`, { signal });
    },
  });

export const entryQuery = (id: string) =>
  queryOptions({
    queryKey: entryKeys.detail(id),
    queryFn: async ({ signal }) => (await api<{ data: Entry }>(`/entries/${id}`, { signal })).data,
  });
```

Pass `signal` through to `api()` so Query can cancel a request whose result nobody needs any more, for example when the editor pages quickly.

## Loaders

| Goal | In the loader | In the component |
| --- | --- | --- |
| Render with data, no loading state (detail screens) | `return context.queryClient.query({ ...opts, staleTime: 'static' })` | `useSuspenseQuery(opts)` |
| Start the fetch early but do not block (paged lists) | `void context.queryClient.query(opts).catch(noop)` | `useQuery({ ...opts, placeholderData: keepPreviousData })` |

`queryClient.query()` returns cached data when it is fresh enough and fetches otherwise. With `staleTime: 'static'` it returns any cached data without a refetch, which is what `ensureQueryData` did; `ensureQueryData`, `fetchQuery` and `prefetchQuery` are all deprecated in 5.108 in favor of `query()`. `query()` does not retry unless `retry` is set, and it does not accept observer-only options such as `placeholderData`, so set those at the `useQuery` call. The `.catch(noop)` on the non-blocking form stops a failed background fetch from becoming an unhandled rejection; the component's own query shows the error.

The component subscribes to the cache, so later refetches and `setQueryData` calls update the screen without rerunning the loader.

## Mutations and invalidation

`useMutation` runs a write; its `onSuccess`, `onError` and `onSettled` callbacks update the cache. After a write:

1. Put the server's response into the detail key with `setQueryData`, so the screen shows the saved state at once.
2. Invalidate the list prefix of the same resource, so lists refetch when next shown.
3. Invalidate other keys only when the write changed them on the server (for example, a term rename changes how entries show their terms).

```ts
const save = useMutation({
  mutationFn: (values: EntryFormValues) => updateEntry(entry.id, { type: entry.type, lang: entry.lang, ...values }),
  onSuccess: (saved) => {
    queryClient.setQueryData(entryQuery(entry.id).queryKey, saved);
    void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
  },
});
```

`invalidateQueries` marks matching queries stale and refetches the ones on screen; the others refetch when next used. Never call it with no filter.

Keep cache writes from a mutation response on detail keys (`setQueryData`) and invalidate lists. Do not append a created item to a cached list: the list's sort order, filters and page size are decided by the server, so a hand-edited list shows the item on the wrong page or under the wrong filter.

## Optimistic updates

Use an optimistic update only where the result is certain and a flicker would hurt, such as a toggle or reordering menu items. Saves that the server validates should wait for the response, so field errors land on the form instead of a value that then reverts.

The v5 shape, from the TanStack Query optimistic-updates guide: cancel in-flight fetches of the key, snapshot, write the guess, roll back on error, refetch when settled. Here, moving an entry to the trash:

```ts
export function useTrashEntry() {
  return useMutation({
    mutationFn: (id: string) =>
      api<void>(`/entries/${id}/status`, { method: 'POST', body: JSON.stringify({ status: 'trash' }) }),
    onMutate: async (id, context) => {
      const { queryKey } = entryQuery(id);
      await context.client.cancelQueries({ queryKey, exact: true });
      const previous = context.client.getQueryData(queryKey);
      context.client.setQueryData(queryKey, (old) => (old ? { ...old, status: 'trash' as const } : old));
      return { previous };
    },
    onError: (_err, id, onMutateResult, context) => {
      context.client.setQueryData(entryQuery(id).queryKey, onMutateResult?.previous);
    },
    onSettled: (_data, _err, _id, _onMutateResult, context) =>
      context.client.invalidateQueries({ queryKey: entryKeys.all }),
  });
}
```

`cancelQueries` stops an older refetch from overwriting the guess. The `onMutate` return value reaches `onError` as `onMutateResult`, and `context.client` is the `QueryClient`, so the hook needs no `useQueryClient()`. `onSettled` refetches lists and the detail, because the server's answer is the truth either way.

### Every cached page of a list

A list screen has one cache entry per page and filter (`entryKeys.list(filters)`), and the editor may have visited several. An optimistic edit from the list must change all of them, or going back to page 2 shows the trashed entry again until the refetch lands. `getQueriesData` on the list prefix returns every cached page with its key:

```ts
type EntryList = { data: Entry[] };

export function useTrashFromList() {
  return useMutation({
    mutationFn: (id: string) =>
      api<void>(`/entries/${id}/status`, { method: 'POST', body: JSON.stringify({ status: 'trash' }) }),
    onMutate: async (id, { client }) => {
      await client.cancelQueries({ queryKey: entryKeys.lists() });
      const pages = client.getQueriesData<EntryList>({ queryKey: entryKeys.lists() });
      for (const [key, page] of pages) {
        if (page) client.setQueryData<EntryList>(key, { ...page, data: page.data.filter((e) => e.id !== id) });
      }
      return { pages };
    },
    onError: (_err, _id, result, { client }) => {
      for (const [key, page] of result?.pages ?? []) client.setQueryData(key, page);
    },
    onSettled: (_data, _err, _id, _result, { client }) => client.invalidateQueries({ queryKey: entryKeys.lists() }),
  });
}
```

The snapshot is every page as it was, so a failure restores them all. Removing a row shortens its page by one and leaves the next page's first row unseen; the invalidation in `onSettled` refetches with the server's offsets and fixes that. This mutation sets its own `onError`, so the failure toast comes from the `MutationCache` handler, not from here.

## Paging

Each page is its own cache entry because `page` is in the key. Without help, changing the page swaps the screen to a loading state. `placeholderData: keepPreviousData` keeps showing the last page until the new one arrives, and `isPlaceholderData` says when that is happening:

```tsx
const { data, isPending, isError, isPlaceholderData } = useQuery({
  ...entryListQuery(search),
  placeholderData: keepPreviousData,
});
```

Disable "Next" while `isPlaceholderData` is true, so a double click cannot skip a page. The admin list endpoints take `limit` (default 50, at most 100) and `offset` and return `{ data: [...] }` with no total, so "Next" is also disabled when a page comes back shorter than the page size.
