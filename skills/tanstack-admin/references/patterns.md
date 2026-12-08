# Admin patterns

How this repository puts Router and Query together. Each section says whether it describes code that exists in `admin/src` or a **pattern** for a screen that is not built yet. Every example was type-checked against the installed versions (see [SKILL.md](../SKILL.md#stack)) in a scratch copy of `admin/src`. Short excerpts lean on names defined in the longer examples.

## Module layout (pattern)

`admin/src` has `api.ts`, `main.tsx` and `routes/` today. As screens arrive, put each resource's types, key factory, `queryOptions` and write functions in one module beside `api.ts` (for example `src/entries.ts`), and import it from the route files. Route files then hold only the route and its components, which keeps code splitting effective (see [router.md](router.md#route-files)).

## API client and types (exists)

`api<T>(path, init)` in `admin/src/api.ts` prefixes `/api/v1/admin`, sends the session cookie and `X-CMS-CSRF: 1`, returns `undefined` for 204 and parses JSON otherwise. On an error status it throws `ApiError` with `status`, `message` (the Problem's `detail`, or a generic sentence) and `field` (the first entry in the Problem's `errors`, if any). A 429 gets a fixed "Too many attempts" message.

The admin's response bodies are `{ "data": ... }`, so unwrap `.data` in the `queryFn`, as `sessionQuery` does.

Types come from the generated schema in `web/`, which `scripts/gen-api-types.sh` writes from `api/openapi/admin.json`:

```ts
import type { components } from '../../web/src/lib/api/admin-schema';

export type Entry = components['schemas']['Entry'];
export type EntryInput = components['schemas']['EntryInput'];
```

The path above is from a module directly in `admin/src`. A type-only import is erased at build time, so the admin bundle does not include anything from `web/`. If an endpoint's types look wrong, fix the spec and rerun the script; do not patch the type locally.

```ts
export function updateEntry(id: string, input: EntryInput) {
  return api<{ data: Entry }>(`/entries/${id}`, { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}
```

## Problem errors in forms (exists in `login.tsx`; helper is a pattern)

The API answers errors as RFC 9457 `application/problem+json`: `status`, `title`, `detail` (safe to show), `code` (`validation`, `conflict`, `forbidden` and so on), `request_id`, and for validation errors `errors: [{ field, message }]`. `api()` keeps `detail` and the first field.

`login.tsx` shows the pattern: one `role="alert"` element holds the message, and the inputs point at it with `aria-describedby` and set `aria-invalid` while there is an error. A small helper keeps the network-failure case consistent across forms:

```ts
export function formError(err: unknown): { summary: string; field?: string } {
  if (err instanceof ApiError) return { summary: err.message, field: err.field };
  return { summary: err ? 'Could not reach the server.' : '' };
}
```

```tsx
const error = formError(save.error);

<div role="alert" id="entry-error" className="form-error">
  {error.summary}
</div>
<input
  id="title"
  value={title}
  onChange={(e) => setTitle(e.target.value)}
  aria-invalid={error.field === 'title' ? true : undefined}
  aria-describedby={error.field === 'title' ? 'entry-error' : undefined}
/>
```

The server reports one field per error today. If a form needs every entry in `errors`, extend `ApiError` to keep the whole Problem (as `web/src/lib/api/client.ts` does) rather than parsing the response a second time.

## Paged list with filters (pattern)

The entries list, with the page and language in the URL. The `entryListQuery` and `entryKeys` it uses are in [query.md](query.md#queryoptions).

```tsx
import { keepPreviousData, noop, useQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';

type EntrySearch = { page: number; lang?: string };

export const Route = createFileRoute('/_app/entries/')({
  validateSearch: (search: Record<string, unknown>): EntrySearch => {
    const page = Number(search.page);
    return {
      page: Number.isInteger(page) && page > 0 ? page : 1,
      lang: typeof search.lang === 'string' && search.lang !== '' ? search.lang : undefined,
    };
  },
  loaderDeps: ({ search }) => ({ page: search.page, lang: search.lang }),
  loader: ({ context, deps }) => {
    void context.queryClient.query(entryListQuery(deps)).catch(noop);
  },
  component: EntriesPage,
});

function EntriesPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const { data, isPending, isError, isPlaceholderData } = useQuery({
    ...entryListQuery(search),
    placeholderData: keepPreviousData,
  });

  if (isPending) return <p>Loading…</p>;
  if (isError) return <p role="alert">Could not load entries.</p>;
  return (
    <>
      <select
        aria-label="Language"
        value={search.lang ?? ''}
        onChange={(e) => void navigate({ search: (prev) => ({ ...prev, lang: e.target.value || undefined, page: 1 }) })}
      >
        <option value="">All languages</option>
        <option value="en">English</option>
      </select>
      <ul aria-busy={isPlaceholderData}>
        {data.data.map((entry) => (
          <li key={entry.id}>
            <Link to="/entries/$id" params={{ id: entry.id }}>
              {entry.title}
            </Link>
          </li>
        ))}
      </ul>
      <Link from={Route.fullPath} to="." search={(prev) => ({ ...prev, page: prev.page - 1 })} disabled={search.page === 1}>
        Previous
      </Link>
      <Link
        from={Route.fullPath}
        to="."
        search={(prev) => ({ ...prev, page: prev.page + 1 })}
        disabled={isPlaceholderData || data.data.length < PAGE_SIZE}
      >
        Next
      </Link>
    </>
  );
}
```

- The filter change sets `page: 1` in the same navigation, so there is never a render with the new filter and the old page.
- The loader does not await the list, so a page change renders at once with the previous page (`keepPreviousData`) instead of waiting in the router.
- `GET /api/v1/admin/entries` takes only `limit` and `offset` today and ignores `lang`. Ship the language filter together with the API change tracked with the translation screens (#57), not before, or the filter will look broken. The language list in the `<select>` should come from the site's language settings, not a hard-coded list.

## Entry editor (pattern)

The detail screen loads with a blocking loader and renders the form keyed by the entry's id and `updated_at`:

```tsx
export const Route = createFileRoute('/_app/entries/$id')({
  loader: ({ context, params }) => context.queryClient.query({ ...entryQuery(params.id), staleTime: 'static' }),
  component: EntryPage,
});

function EntryPage() {
  const { id } = Route.useParams();
  const { data: entry } = useSuspenseQuery(entryQuery(id));
  return <EntryForm key={`${entry.id}:${entry.updated_at}`} entry={entry} />;
}
```

The `key` resets the form's local state whenever the stored entry changes: after a save, after a reload, and when the editor switches to a translation. Without it, React keeps the old component and its state, and a rich-text editor keeps showing the previous document.

The form holds the edits in local state, saves with a mutation and blocks navigation while dirty:

```tsx
function EntryForm({ entry }: { entry: Entry }) {
  const queryClient = useQueryClient();
  const [title, setTitle] = useState(entry.title);
  const [conflict, setConflict] = useState(false);
  const dirty = title !== entry.title;

  const save = useMutation({
    mutationFn: () => updateEntry(entry.id, { type: entry.type, lang: entry.lang, slug: entry.slug, title }),
    onSuccess: (saved) => {
      queryClient.setQueryData(entryQuery(entry.id).queryKey, saved);
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) setConflict(true);
    },
  });

  const blocker = useBlocker({
    shouldBlockFn: () => dirty,
    enableBeforeUnload: () => dirty,
    withResolver: true,
  });

  function reload() {
    setConflict(false);
    void queryClient.invalidateQueries({ queryKey: entryKeys.detail(entry.id), exact: true });
  }

  // render: the form, the error summary, the conflict dialog and the blocker dialog
}
```

The blocker dialog is in [router.md](router.md#blocking-navigation-with-unsaved-changes).

### Stale save: reload or overwrite

Issue #22 adds an entry version and makes `PUT /entries/{id}` answer 409 when the version sent is older than the stored one. Until it lands, an entry save answers 409 only when another entry already has the same type, language and slug, and `Entry` has no version field; do not build the dialog against a guessed field name. Once it lands:

- The form sends the version it loaded with every save.
- On 409, show a dialog with two choices. **Reload** invalidates the detail key; the refetched entry has a new `updated_at`, so the keyed form remounts with the other editor's text. **Overwrite** fetches the latest entry for its version and resends the editor's own input with that version.
- Never retry the save automatically; the choice belongs to the editor.
- On a successful save, keep the version from the response, so the next save is not rejected as stale.

```tsx
{conflict && (
  <div role="alertdialog" aria-labelledby="conflict-title">
    <p id="conflict-title">Someone else saved this entry after you opened it.</p>
    <button type="button" onClick={reload}>
      Reload their version
    </button>
  </div>
)}
```

Autosave (also #22 and #52) saves every 2 seconds without a revision; an explicit save makes one. Debounce autosave so only one save is in flight, otherwise two quick saves race and the second can be rejected as stale.

## Bulk actions (pattern)

Run bulk writes at most 5 at a time and keep the failures selected:

```ts
export async function runLimited<T>(items: T[], limit: number, run: (item: T) => Promise<unknown>): Promise<T[]> {
  const failed: T[] = [];
  let next = 0;
  async function worker() {
    while (next < items.length) {
      const item = items[next++];
      try {
        await run(item);
      } catch {
        failed.push(item);
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return failed;
}
```

```tsx
async function trashSelected() {
  setBusy(true);
  const failed = await runLimited(selected, 5, (id) =>
    api(`/entries/${id}/status`, { method: 'POST', body: JSON.stringify({ status: 'trash' }) }),
  );
  setSelected(failed);
  setBusy(false);
  void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
}
```

Each worker takes the next item when its previous request finishes, so a slow request does not hold up the other four. Invalidate the list once at the end, not after every item. Tell the editor how many failed; the rows that stay selected show which.

## Current user and permissions

`sessionQuery` (`['session']`) is the only source of the signed-in user. Read it with `useSuspenseQuery(sessionQuery)` inside `_app`, where the guard has already loaded it. On login, `login.tsx` writes the user into the cache with `setQueryData`; on logout, `_app.tsx` clears the whole cache. A 403 anywhere refetches it ([query.md](query.md#refetch-the-user-on-403-pattern)). Hiding a button by role is a convenience; the API enforces capabilities on every request.
