import { keepPreviousData, noop, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { useState } from 'react';
import { z } from 'zod';
import { runLimited } from '../../../bulk';
import {
  duplicateEntry,
  entryKeys,
  entryListQuery,
  type EntryStatus,
  PAGE_SIZE,
  setStatus,
  STATUSES,
  TYPES,
} from '../../../entries';
import { languageList, languagesQuery } from '../../../languages';
import { showToast } from '../../../toast';

const EntrySearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
  type: z.enum(TYPES).optional().catch(undefined),
  lang: z.string().min(1).optional().catch(undefined),
  status: z.enum(STATUSES).optional().catch(undefined),
  q: z.string().min(1).optional().catch(undefined),
});

export const Route = createFileRoute('/_app/entries/')({
  validateSearch: EntrySearch,
  loaderDeps: ({ search }) => search,
  loader: ({ context, deps }) => {
    void context.queryClient.query(entryListQuery(deps)).catch(noop);
  },
  component: EntriesPage,
});

const BULK_LIMIT = 5;

function EntriesPage() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const { data, isPending, isError, isPlaceholderData } = useQuery({
    ...entryListQuery(search),
    placeholderData: keepPreviousData,
  });
  const siteLanguages = useQuery(languagesQuery);
  const [selected, setSelected] = useState<string[]>([]);
  const [bulkBusy, setBulkBusy] = useState(false);

  const languages = languageList(
    siteLanguages.data,
    (data?.data ?? []).map((e) => e.lang).concat(search.lang ?? []),
  );

  function setFilter(patch: Partial<typeof search>) {
    void navigate({ search: (prev) => ({ ...prev, ...patch, page: 1 }) });
  }

  const statusChange = useMutation({
    mutationFn: ({ id, status }: { id: string; status: EntryStatus }) => setStatus(id, status),
    onSuccess: (entry) => {
      queryClient.setQueryData(entryKeys.detail(entry.id), entry);
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
    },
  });
  const duplicate = useMutation({
    mutationFn: duplicateEntry,
    onSuccess: (copy) => {
      showToast(`Created “${copy.title}” as a draft.`);
      void queryClient.invalidateQueries({ queryKey: entryKeys.lists() });
    },
  });

  async function bulk(status: EntryStatus, verb: string) {
    setBulkBusy(true);
    const failed = await runLimited(selected, BULK_LIMIT, (id) => setStatus(id, status));
    setSelected(failed);
    setBulkBusy(false);
    void queryClient.invalidateQueries({ queryKey: entryKeys.all });
    if (failed.length > 0) {
      showToast(`Could not ${verb} ${failed.length} of the selected entries. They are still selected.`);
    }
  }

  const rows = data?.data ?? [];
  const allSelected = rows.length > 0 && rows.every((e) => selected.includes(e.id));
  const filtered = Boolean(search.type || search.lang || search.status || search.q);

  return (
    <section className="entries">
      <h1>Entries</h1>
      <form className="filters" role="search" aria-label="Filter entries" onSubmit={(e) => e.preventDefault()}>
        <label>
          Type
          <select value={search.type ?? ''} onChange={(e) => setFilter({ type: EntrySearch.shape.type.parse(e.target.value || undefined) })}>
            <option value="">All types</option>
            {TYPES.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </select>
        </label>
        <label>
          Language
          <select value={search.lang ?? ''} onChange={(e) => setFilter({ lang: e.target.value || undefined })}>
            <option value="">All languages</option>
            {languages.map((l) => (
              <option key={l} value={l}>
                {l}
              </option>
            ))}
          </select>
        </label>
        <label>
          Status
          <select
            value={search.status ?? ''}
            onChange={(e) => setFilter({ status: EntrySearch.shape.status.parse(e.target.value || undefined) })}
          >
            <option value="">Any status</option>
            {STATUSES.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
        </label>
        <label>
          Search
          <input
            type="search"
            defaultValue={search.q ?? ''}
            key={search.q ?? ''}
            onKeyDown={(e) => {
              if (e.key === 'Enter') setFilter({ q: e.currentTarget.value.trim() || undefined });
            }}
            onBlur={(e) => {
              const q = e.currentTarget.value.trim() || undefined;
              if (q !== search.q) setFilter({ q });
            }}
          />
        </label>
      </form>
      {filtered && (
        <p className="hint">Filters narrow the entries on this page; the server does not filter the list yet.</p>
      )}

      <div className="bulk" role="toolbar" aria-label="Bulk actions">
        <span>{selected.length} selected</span>
        <button type="button" disabled={bulkBusy || selected.length === 0} onClick={() => void bulk('published', 'publish')}>
          Publish
        </button>
        <button type="button" disabled={bulkBusy || selected.length === 0} onClick={() => void bulk('trash', 'trash')}>
          Move to trash
        </button>
        {bulkBusy && <span aria-live="polite">Working…</span>}
      </div>

      {isPending ? (
        <p>Loading…</p>
      ) : isError ? (
        <p role="alert">Could not load entries.</p>
      ) : (
        <table aria-busy={isPlaceholderData}>
          <thead>
            <tr>
              <th scope="col">
                <input
                  type="checkbox"
                  aria-label="Select all entries on this page"
                  checked={allSelected}
                  onChange={(e) =>
                    setSelected(
                      e.target.checked
                        ? [...new Set([...selected, ...rows.map((r) => r.id)])]
                        : selected.filter((id) => !rows.some((r) => r.id === id)),
                    )
                  }
                />
              </th>
              <th scope="col">Title</th>
              <th scope="col">Type</th>
              <th scope="col">Language</th>
              <th scope="col">Status</th>
              <th scope="col">Updated</th>
              <th scope="col">Actions</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && (
              <tr>
                <td colSpan={7}>No entries match.</td>
              </tr>
            )}
            {rows.map((entry) => (
              <tr key={entry.id}>
                <td>
                  <input
                    type="checkbox"
                    aria-label={`Select ${entry.title}`}
                    checked={selected.includes(entry.id)}
                    onChange={(e) =>
                      setSelected(e.target.checked ? [...selected, entry.id] : selected.filter((id) => id !== entry.id))
                    }
                  />
                </td>
                <td>
                  <Link to="/entries/$id" params={{ id: entry.id }}>
                    {entry.title}
                  </Link>
                  <div className="hint">/{entry.slug}</div>
                </td>
                <td>{entry.type}</td>
                <td>{entry.lang}</td>
                <td>{entry.status}</td>
                <td>{new Date(entry.updated_at).toLocaleString()}</td>
                <td className="row-actions">
                  {entry.status === 'trash' ? (
                    <button
                      type="button"
                      disabled={statusChange.isPending}
                      onClick={() => statusChange.mutate({ id: entry.id, status: 'draft' })}
                    >
                      Restore
                    </button>
                  ) : (
                    <button
                      type="button"
                      disabled={statusChange.isPending}
                      onClick={() => statusChange.mutate({ id: entry.id, status: 'trash' })}
                    >
                      Trash
                    </button>
                  )}
                  <button type="button" disabled={duplicate.isPending} onClick={() => duplicate.mutate(entry)}>
                    Duplicate
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <nav className="pager" aria-label="Pages">
        <Link
          from={Route.fullPath}
          to="."
          search={(prev) => ({ ...prev, page: prev.page - 1 })}
          disabled={search.page === 1}
        >
          Previous
        </Link>
        <span>Page {search.page}</span>
        <Link
          from={Route.fullPath}
          to="."
          search={(prev) => ({ ...prev, page: prev.page + 1 })}
          disabled={isPlaceholderData || !data || data.raw < PAGE_SIZE}
        >
          Next
        </Link>
      </nav>
    </section>
  );
}
