# Admin patterns

How this repository puts Router and Query together. Each section says whether it describes code that exists in `admin/src` or a **pattern** for a screen that is not built yet. Every example was type-checked against the installed versions (see [SKILL.md](../SKILL.md#stack)) in a scratch copy of `admin/src`. Short excerpts lean on names defined in the longer examples.

## Module layout (pattern)

`admin/src` has `api.ts`, `form-errors.ts`, `main.tsx` and `routes/` today. As screens arrive, put each resource's types, key factory, `queryOptions` and write functions in one module beside `api.ts` (for example `src/entries.ts`), and import it from the route files. Route files then hold only the route and its components, which keeps code splitting effective (see [router.md](router.md#route-files)).

## API client and types (exists)

`api<T>(path, init)` in `admin/src/api.ts` prefixes `/api/v1/admin`, sends the session cookie and `X-CMS-CSRF: 1`, returns `undefined` for 204 and parses JSON otherwise. On an error status it throws `ApiError` with `status`, `message` (the Problem's `detail`, or a generic sentence), `errors` (every `{ field, message }` entry in the Problem's `errors`, possibly empty) and `field` (the first entry's field). A 429 gets a fixed "Too many attempts" message.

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

## Session expiry and sign-out (pattern)

Today `sessionQuery` throws `ApiError` on 401 and the guard turns that into a redirect. A session that ends while the editor is already inside `_app` is caught by the query client: the next 401 refetches the session once, and when that answers 401 too, `endExpiredSession` in `src/auth.ts` marks the session ended. `SessionWatch` (`src/SessionDialogs.tsx`), which also warns five minutes before an idle session ends, then opens a sign-in dialog over the page. When the same user signs in again, here or in another tab, the page stays mounted with everything typed in it and its queries refetch; the page remounts only when another user signed in (`followSession`). So a form needs nothing of its own to survive this, as long as it does not unmount when a refetch fails: `onQueryError` in `src/query-client.ts` keeps an answer already on screen through a 401. The entry editor also keeps its unsaved text in the browser (`src/editor/draft-store.ts`), one copy per open editor, and offers it when the entry is opened after a reload. The cached user stays: removed under the mounted shell, `useSuspenseQuery` would refetch, get a 401 and throw to the error screen with the text. The pattern below makes "signed out" a value instead of an error, so the shell can react to it.

The session query returns `null` on 401 and throws only for other failures:

```ts
// api.ts
export const sessionQuery = queryOptions({
  queryKey: ['session'],
  queryFn: async ({ signal }): Promise<User | null> => {
    try {
      return (await api<{ data: User }>('/session', { signal })).data;
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return null;
      throw err;
    }
  },
  retry: false,
  staleTime: 60_000,
});

// Only under _app: the guard and the shell render nothing without a user.
export function useUser(): User {
  const { data } = useSuspenseQuery(sessionQuery);
  if (!data) throw new Error('useUser called outside the signed-in shell');
  return data;
}
```

Screens under `_app` read the user with `useUser()`, so they keep a non-null `User` type. Today the session query throws on 401 and the guard in `beforeLoad` redirects on that error ([router.md](router.md#return-to-the-page-after-login)); once the query returns `null` instead, the guard checks for `null` the same way. The shell watches the same query and sends the editor to `/login` with a return path when it turns `null`:

```tsx
// routes/_app.tsx
async function clearSession(queryClient: QueryClient) {
  // A session answer still in flight must not sign the user back in.
  await queryClient.cancelQueries({ queryKey: sessionQuery.queryKey });
  queryClient.setQueryData(sessionQuery.queryKey, null);
  queryClient.removeQueries({ predicate: (query) => query.queryKey[0] !== sessionQuery.queryKey[0] });
}

function AppShell() {
  const { data: user } = useSuspenseQuery(sessionQuery);
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const href = useRouterState({ select: (s) => s.location.href });

  useEffect(() => {
    if (user === null) void navigate({ to: '/login', search: loginSearch(href) });
  }, [user, href, navigate]);

  const signOut = useMutation({
    mutationFn: logout,
    onSettled: async () => {
      await navigate({ to: '/login' });
      await clearSession(queryClient);
    },
  });

  if (!user) return null;
  // render the shell and <Outlet />
}
```

- **How the session turns `null`.** Any query or mutation that gets a 401 invalidates `['session']` ([query.md](query.md#the-client-setup)), and the session query also refetches on window focus once it is older than its `staleTime`. Either refetch returns `null` and the effect navigates.
- **The return path.** The effect passes the current page through `loginSearch`, so after signing in again the editor lands where they were. As written, the snippet loses pending edits: when the session turns `null`, `if (!user) return null` unmounts the `<Outlet />`, and the screen's `useBlocker` goes with it before the effect navigates, so nothing asks. Today's `endExpiredSession` avoids this by keeping the cached user and the page under the dialog. Building the pattern means keeping the shell and the screen mounted, with `useUser()` still returning a user, until the navigation leaves `_app`; only then does "Stay" keep the text while the editor signs in again from another tab. Sign-out is different: it ignores the guard, because the editor chose to end the session.
- **Sign-out navigates first, then clears.** Leaving `_app` first unmounts the shell, so the `null` it would see does not start a second navigation with a return path. `clearSession` then cancels an in-flight session fetch, sets the session to `null` and removes every other cached query, so the next user starts from an empty cache and a late answer cannot restore the old user. It replaces today's `queryClient.clear()`, which also drops the session entry and lets a mounted observer fetch it again.

## Forms: react-hook-form and zod (exists in `login.tsx` and `form-errors.ts`)

Every new form is `react-hook-form` with a zod schema through `zodResolver`; `login.tsx` is the first. `reset-password.tsx` still uses plain state and moves over when it is next touched. The schema is written first and the form's type is `z.infer` of it, so the two cannot drift; there is no `useState` per field and no hand-written validation.

- **Match the API's limits, no stricter.** Copy `minLength`, `maxLength`, `enum` and `required` from the request body in `api/openapi/admin.json`, so the editor hears about a problem before the round trip. A rule the server does not have would block input the server accepts. The server still validates; client checks are a convenience.
- **Count what the server counts.** Go's `len()` counts bytes, zod's `.min()` and `.max()` count UTF-16 code units. Where the server limits bytes (passwords: bcrypt reads at most 72), refine on `new TextEncoder().encode(value).length` in the form that sets the password (reset or create), never in sign-in.
- **Validate on submit** (the default mode). Errors then show after the first attempt and clear as the editor fixes them (`reValidateMode: 'onChange'`), and `handleSubmit` focuses the first invalid field.
- **`register` for native inputs, `Controller` for anything else** (the rich-text editor, a date picker). Mark an input with `aria-invalid` and point `aria-describedby` at its message only while it has an error.

The API answers errors as RFC 9457 `application/problem+json`: `status`, `title`, `detail` (safe to show), `code` (`validation`, `conflict`, `forbidden` and so on), `request_id`, and for validation errors `errors: [{ field, message }]`. `applyServerErrors(err, setError, fields)` in `admin/src/form-errors.ts` puts them on the form:

- every `errors[]` entry whose `field` is in `fields` becomes that field's error, two entries for one field are joined, and the first invalid field in `fields` order gets focus;
- an entry for a field the form does not show, a Problem without `errors[]` and a network failure set `root.server`, shown in the form's `role="alert"` summary;
- `fields` is an allow-list in visual order: the server's field names are not trusted to be form paths.

```tsx
const EntryFormSchema = z.object({
  title: z.string().trim().min(1, 'Enter a title.').max(500, 'Titles are at most 500 characters.'),
  slug: z.string().trim().min(1, 'Enter a slug.'),
});
type EntryFormValues = z.infer<typeof EntryFormSchema>;
const entryFields = ['title', 'slug'] as const;

const {
  register,
  handleSubmit,
  setError,
  formState: { errors },
} = useForm<EntryFormValues>({
  resolver: zodResolver(EntryFormSchema),
  defaultValues: { title: entry.title, slug: entry.slug },
});

const save = useMutation({
  mutationFn: (values: EntryFormValues) => updateEntry(entry.id, { type: entry.type, lang: entry.lang, ...values }),
  meta: { errorToast: false },
  onError: (err) => applyServerErrors(err, setError, entryFields),
});

<form onSubmit={handleSubmit((values) => save.mutate(values))} noValidate>
  <div role="alert" id="entry-error" className="form-error">
    {errors.root?.server?.message}
  </div>
  <label htmlFor="title">Title</label>
  <input
    id="title"
    {...register('title')}
    aria-invalid={errors.title ? true : undefined}
    aria-describedby={errors.title ? 'title-error' : undefined}
  />
  {errors.title && (
    <p id="title-error" className="form-error">
      {errors.title.message}
    </p>
  )}
</form>
```

`login.tsx` is the exception to per-field server errors: a failed sign-in marks both inputs and shows `detail` in the summary, so it never says which of email or password was wrong. Its client checks (an email, a non-empty password) are still per field, because they only describe what the editor typed. It does not check password length: the server sets that rule on reset, and an older account may predate it.

## Paged list with filters (pattern)

The entries list, with the page and language in the URL. The `entryListQuery` and `entryKeys` it uses are in [query.md](query.md#queryoptions).

```tsx
import { keepPreviousData, noop, useQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { z } from 'zod';

const EntrySearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
  lang: z.string().min(1).optional().catch(undefined),
});

export const Route = createFileRoute('/_app/entries/')({
  validateSearch: EntrySearch,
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

- Each param has its own `.catch()`, so a bad `?page=` in a shared link keeps the language filter (see [router.md](router.md#search-params)).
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

The `key` resets the form (its `defaultValues` and everything typed) whenever the stored entry changes: after a save, after a reload, and when the editor switches to a translation. Without it, React keeps the old component and its state, and a rich-text editor keeps showing the previous document.

The form holds the edits in `react-hook-form`, saves with a mutation and blocks navigation while dirty. `EntryFormSchema`, `entryFields` and `EntryFormValues` are from the section above:

```tsx
function EntryForm({ entry }: { entry: Entry }) {
  const queryClient = useQueryClient();
  const [conflict, setConflict] = useState(false);
  const {
    register,
    handleSubmit,
    setError,
    formState: { errors, isDirty },
  } = useForm<EntryFormValues>({
    resolver: zodResolver(EntryFormSchema),
    defaultValues: { title: entry.title, slug: entry.slug },
  });

  const save = useMutation({
    mutationFn: (values: EntryFormValues) => updateEntry(entry.id, { type: entry.type, lang: entry.lang, ...values }),
    // The form's own role="alert" summary shows the error; no toast on top of it.
    meta: { errorToast: false },
    onSuccess: (saved) => {
      queryClient.setQueryData(entryQuery(entry.id).queryKey, saved);
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) setConflict(true);
      else applyServerErrors(err, setError, entryFields);
    },
  });

  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => isDirty && next.pathname !== current.pathname,
    enableBeforeUnload: () => isDirty,
    withResolver: true,
  });

  function reload() {
    setConflict(false);
    void queryClient.invalidateQueries({ queryKey: entryKeys.detail(entry.id), exact: true });
  }

  // render: the form as in the section above, the conflict dialog and the blocker dialog
}
```

Read `formState.isDirty` in render, as above: `react-hook-form` tracks only the form-state fields a component reads, so `isDirty` read for the first time inside `shouldBlockFn` is stale. It compares the fields with `defaultValues`, so typing a title and deleting it again is not dirty. The blocker dialog is in [router.md](router.md#blocking-navigation-with-unsaved-changes).

### Stale save: reload or overwrite

Issue #22 adds an entry version and makes `PUT /entries/{id}` answer 409 when the version sent is older than the stored one. Until it lands, an entry save answers 409 only when another entry already has the same type, language and slug, and `Entry` has no version field; do not build the dialog against a guessed field name. Once it lands:

- The form sends the version it loaded with every save.
- On 409, show a dialog with two choices. **Reload** invalidates the detail key; the refetched entry has a new `updated_at`, so the keyed form remounts with the other editor's text. **Overwrite** fetches the latest entry for its version and resends the editor's own input (`getValues()`) with that version.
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

### Autosave (pattern, for #22)

Autosave (also #52) saves without a revision; an explicit save makes one. Three rules keep it from losing work or tripping the stale-save check:

- **Debounce by 2 seconds**, so a save starts after the editor pauses, not on every keystroke.
- **Wait while a save is pending.** Two saves in flight race: the second carries the version the first is about to replace and comes back 409. The hook below does not start its timer while `saving` is true and starts it again when the save finishes.
- **Flush on unmount.** Leaving the editor inside the debounce window would drop the last 2 seconds of typing, so the hook saves once more on unmount. The flush must send the entry version like any other save, so the server can still answer 409; a flush without the version would overwrite another editor's work.

```ts
// src/autosave.ts
export function useAutosave(dirty: boolean, saving: boolean, save: () => void) {
  useEffect(() => {
    if (!dirty || saving) return;
    const timer = setTimeout(save, 2000);
    return () => clearTimeout(timer);
  }, [dirty, saving, save]);

  const latest = useRef({ dirty, save });
  useEffect(() => {
    latest.current = { dirty, save };
  });
  useEffect(
    () => () => {
      if (latest.current.dirty) latest.current.save();
    },
    [],
  );
}
```

In `EntryForm`, autosave only what passes the schema, without touching the form's errors or focus, and move the saved values into `defaultValues` so `isDirty` turns false:

```tsx
// getValues and reset come from the form's useForm() call
const save = useMutation({
  mutationFn: (values: EntryFormValues) => updateEntry(entry.id, { type: entry.type, lang: entry.lang, ...values }),
  meta: { errorToast: false },
  onSuccess: (saved, values) => {
    queryClient.setQueryData(entryQuery(entry.id).queryKey, saved);
    reset(values, { keepValues: true });
  },
});
useAutosave(isDirty, save.isPending, () => {
  const parsed = EntryFormSchema.safeParse(getValues());
  if (parsed.success) save.mutate(parsed.data);
});
```

- **`safeParse`, not `handleSubmit`.** `handleSubmit` would show errors and move focus to a half-typed field every 2 seconds; an invalid draft simply waits, and the explicit save shows the errors.
- **`reset(values, { keepValues: true })`** makes the values that were sent the new `defaultValues` and keeps what is in the inputs, so text typed while the save was in flight stays dirty and saves next.
- The unmount flush reads `save` through a ref, so it sends the latest fields and the latest version, not the ones from the first render. The blocker still covers a pending save, so a click on a link while a save is in flight asks first instead of racing the flush.
- Once autosave is on, key the form by `entry.id` alone: a key with `updated_at` remounts the form after every autosave, which drops anything typed while the save was in flight and fires the flush. The Reload choice after a 409 then calls `reset()` with the refetched entry itself.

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

`sessionQuery` (`['session']`) is the only source of the signed-in user. Read it with `useSuspenseQuery(sessionQuery)` inside `_app`, where the guard has already loaded it (with the session-expiry pattern, `useUser()`). On login, `login.tsx` writes the user into the cache with `setQueryData`; on logout, `_app.tsx` clears the whole cache. A 401 or 403 anywhere refetches it ([query.md](query.md#the-client-setup)), and a session that comes back `null` sends the editor to `/login` ([Session expiry and sign-out](#session-expiry-and-sign-out-pattern)). Hiding a button by role is a convenience; the API enforces capabilities on every request.
