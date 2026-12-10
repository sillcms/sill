import { keepPreviousData, useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { z } from 'zod';
import { ApiError } from '../../../api';
import { type Entry, entryKeys, entryQuery } from '../../../entries';
import { invalidateEntryWrites } from '../../../nav';
import {
  createTranslation,
  entryTranslationsQuery,
  type LanguageProgress,
  sourceEntriesQuery,
  STATUS_LABELS,
  TRANSLATION_PAGE_SIZE,
  type TranslationProgress,
  translationKeys,
  translationSummaryQuery,
} from '../../../translations';

const TranslationSearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
});

export const Route = createFileRoute('/_app/translations/')({
  validateSearch: TranslationSearch,
  component: TranslationsPage,
});

function TranslationsPage() {
  const summary = useQuery(translationSummaryQuery);

  return (
    <section className="entries translations">
      <h1>Translations</h1>
      {summary.isPending ? (
        <p>Loading…</p>
      ) : summary.isError ? (
        <p role="alert">
          {summary.error instanceof ApiError && summary.error.status === 403
            ? 'The translation overview is for editors and administrators. Open an entry to see its translations.'
            : 'Could not load translation progress.'}
        </p>
      ) : (
        <>
          <ProgressTable summary={summary.data} />
          {summary.data[0] && <SourceTable source={summary.data[0].lang} />}
        </>
      )}
    </section>
  );
}

function ProgressTable({ summary }: { summary: LanguageProgress[] }) {
  return (
    <table>
      <caption className="visually-hidden">Progress per language</caption>
      <thead>
        <tr>
          <th scope="col">Language</th>
          <th scope="col">Done</th>
          <th scope="col">Needs review</th>
          <th scope="col">In progress</th>
          <th scope="col">Not started</th>
          <th scope="col">Source changed</th>
        </tr>
      </thead>
      <tbody>
        {summary.map((p, i) => (
          <tr key={p.lang}>
            <th scope="row">
              {p.lang}
              {i === 0 && <span className="hint"> (source)</span>}
            </th>
            <td>
              {p.done} / {p.total}
            </td>
            <td>{p.needs_review}</td>
            <td>{p.in_progress}</td>
            <td>{p.not_started}</td>
            <td>{p.source_changed}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function SourceTable({ source }: { source: string }) {
  const search = Route.useSearch();
  const queryClient = useQueryClient();
  const navigate = Route.useNavigate();
  const sources = useQuery({ ...sourceEntriesQuery(source, search.page), placeholderData: keepPreviousData });
  const rows = sources.data?.data ?? [];
  const statuses = useQueries({ queries: rows.map((e) => entryTranslationsQuery(e.id)) });
  const loaded = statuses.flatMap((s) => s.data ?? []);
  const languages = [...new Set(loaded.map((t) => t.lang))].filter((l) => l !== source);

  const create = useMutation({
    mutationFn: async ({ entry, lang }: { entry: Entry; lang: string }) =>
      createTranslation(await queryClient.fetchQuery(entryQuery(entry.id)), lang),
    onSuccess: (created, { entry }) => {
      void queryClient.invalidateQueries({ queryKey: translationKeys.all });
      void queryClient.invalidateQueries({ queryKey: entryKeys.group(entry.translation_group) });
      invalidateEntryWrites(queryClient);
      void navigate({ to: '/translations/$id', params: { id: created.id } });
    },
  });

  function cell(entry: Entry, t: TranslationProgress | undefined) {
    if (!t) return <span className="hint">—</span>;
    const label = (
      <>
        {STATUS_LABELS[t.translation_status ?? 'not_started']}
        {t.source_changed && <span className="hint"> · source changed</span>}
      </>
    );
    if (t.entry_id) {
      return (
        <Link to="/translations/$id" params={{ id: t.entry_id }}>
          {label}
        </Link>
      );
    }
    if (t.entry_exists) return <span className="hint">Exists (not yours to open)</span>;
    return (
      <button
        type="button"
        disabled={create.isPending}
        onClick={() => create.mutate({ entry, lang: t.lang })}
        aria-label={`Create the ${t.lang} translation of ${entry.title}`}
      >
        Create
      </button>
    );
  }

  return (
    <>
      <h2>Entries in {source}</h2>
      {sources.isPending ? (
        <p>Loading…</p>
      ) : sources.isError ? (
        <p role="alert">Could not load entries.</p>
      ) : (
        <table aria-busy={sources.isPlaceholderData}>
          <thead>
            <tr>
              <th scope="col">Source</th>
              {languages.map((l) => (
                <th key={l} scope="col">
                  {l}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && (
              <tr>
                <td colSpan={languages.length + 1}>
                  {sources.data.raw > 0 ? 'Every entry on this page is in the trash. Try the next page.' : `No entries in ${source} on this page.`}
                </td>
              </tr>
            )}
            {rows.map((entry, i) => {
              const status = statuses[i];
              return (
                <tr key={entry.id}>
                  <th scope="row">
                    <Link to="/entries/$id" params={{ id: entry.id }}>
                      {entry.title}
                    </Link>
                    <div className="hint">
                      {entry.type} · {entry.status}
                    </div>
                  </th>
                  {status?.isError ? (
                    <td colSpan={Math.max(languages.length, 1)}>Could not load its translations.</td>
                  ) : (
                    languages.map((l) => (
                      <td key={l}>{status?.data ? cell(entry, status.data.find((t) => t.lang === l)) : '…'}</td>
                    ))
                  )}
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      <nav className="pager" aria-label="Pages">
        <Link from={Route.fullPath} to="." search={(prev) => ({ ...prev, page: prev.page - 1 })} disabled={search.page === 1}>
          Previous
        </Link>
        <span>Page {search.page}</span>
        <Link
          from={Route.fullPath}
          to="."
          search={(prev) => ({ ...prev, page: prev.page + 1 })}
          disabled={sources.isPlaceholderData || !sources.data || sources.data.raw < TRANSLATION_PAGE_SIZE}
        >
          Next
        </Link>
      </nav>
    </>
  );
}
