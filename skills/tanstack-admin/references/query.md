# TanStack Query in the admin app

Version: `@tanstack/react-query` 5.108.6. API details were checked against the TanStack Query v5 docs (via Context7) and the type declarations installed in `admin/node_modules/@tanstack/query-core`. Code marked *pattern* is not in `admin/src` yet; [patterns.md](patterns.md) puts the pieces together.

## The client

`admin/src/main.tsx` creates one `QueryClient` with default options and hands it to both `QueryClientProvider` and the router context, so loaders and components share one cache. On logout, `_app.tsx` calls `queryClient.clear()` so the next user never sees the previous user's data.

Defaults that matter here (Query's own, unchanged in `main.tsx`): queries retry 3 times with a delay that doubles from 1 second, a query is stale as soon as it loads (`staleTime: 0`), and stale queries refetch on window focus and reconnect. `sessionQuery` overrides two of them: `retry: false`, because a 401 will not fix itself, and `staleTime: 60_000`.

### Retry rules (pattern)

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

### Refetch the user on 403 (pattern)

Errors from every query and mutation pass through the cache's `onError`, so one handler covers the whole app:

```ts
export function createQueryClient() {
  const queryClient: QueryClient = new QueryClient({
    queryCache: new QueryCache({ onError: refetchSessionOn403 }),
    mutationCache: new MutationCache({ onError: refetchSessionOn403 }),
    defaultOptions: {
      queries: {
        retry: (failureCount, error) =>
          !(error instanceof ApiError && error.status < 500) && failureCount < 2,
      },
    },
  });
  function refetchSessionOn403(error: Error) {
    if (error instanceof ApiError && error.status === 403) {
      void queryClient.invalidateQueries({ queryKey: sessionQuery.queryKey, exact: true });
    }
  }
  return queryClient;
}
```

The shell reads the user with `useSuspenseQuery(sessionQuery)`, so the refetched role reaches every screen that checks it.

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
  mutationFn: () => updateEntry(entry.id, { type: entry.type, lang: entry.lang, slug: entry.slug, title }),
  onSuccess: (saved) => {
    queryClient.setQueryData(entryQuery(entry.id).queryKey, saved);
    void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
  },
});
```

`invalidateQueries` marks matching queries stale and refetches the ones on screen; the others refetch when next used. Never call it with no filter.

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

## Paging

Each page is its own cache entry because `page` is in the key. Without help, changing the page swaps the screen to a loading state. `placeholderData: keepPreviousData` keeps showing the last page until the new one arrives, and `isPlaceholderData` says when that is happening:

```tsx
const { data, isPending, isError, isPlaceholderData } = useQuery({
  ...entryListQuery(search),
  placeholderData: keepPreviousData,
});
```

Disable "Next" while `isPlaceholderData` is true, so a double click cannot skip a page. The admin list endpoints take `limit` (default 50, at most 100) and `offset` and return `{ data: [...] }` with no total, so "Next" is also disabled when a page comes back shorter than the page size.
