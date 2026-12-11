import { keepPreviousData, useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { Plus, TriangleAlert } from 'lucide-react';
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
  type TranslationStatus,
} from '../../../translations';
import { Badge, type BadgeTone } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { EmptyState, Page, PageHeader, PrevNext, SkeletonRows } from '../../../ui/Page';
import { Table } from '../../../ui/Table';
import '../../../screens.css';

const TranslationSearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
});

export const Route = createFileRoute('/_app/translations/')({
  validateSearch: TranslationSearch,
  component: TranslationsPage,
});

const TONES: Record<TranslationStatus, BadgeTone> = {
  not_started: 'default',
  in_progress: 'info',
  needs_review: 'vio',
  done: 'ok',
};

function TranslationsPage() {
  const summary = useQuery(translationSummaryQuery);

  return (
    <Page>
      <PageHeader title="Translations" sub="Progress per language, and every source entry with its translations." />
      {summary.isPending ? (
        <div className="pg-tbl">
          <Table label="Progress per language">
            <tbody>
              <SkeletonRows cols={6} rows={3} />
            </tbody>
          </Table>
        </div>
      ) : summary.isError ? (
        <p role="alert" className="pg-alert">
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
    </Page>
  );
}

function ProgressTable({ summary }: { summary: LanguageProgress[] }) {
  return (
    <div className="pg-tbl pg-wide">
      <Table label="Progress per language">
        <thead>
          <tr>
            <th scope="col">Language</th>
            <th scope="col">Done</th>
            <th scope="col" className="ui-num">
              Needs review
            </th>
            <th scope="col" className="ui-num">
              In progress
            </th>
            <th scope="col" className="ui-num">
              Not started
            </th>
            <th scope="col" className="ui-num">
              Source changed
            </th>
          </tr>
        </thead>
        <tbody>
          {summary.map((p, i) => (
            <tr key={p.lang}>
              <th scope="row" className="tr-lang">
                <Badge>{p.lang.toUpperCase()}</Badge>
                {i === 0 && <span className="pg-mut"> Source</span>}
              </th>
              <td>
                <span className="tr-done">
                  <span className="tr-bar" aria-hidden>
                    <span className={`tr-fill tr-p${Math.round((p.total ? p.done / p.total : 0) * 10)}`} />
                  </span>
                  <span className="ui-num">
                    {p.done} / {p.total}
                  </span>
                </span>
              </td>
              <td className="ui-num">{p.needs_review}</td>
              <td className="ui-num">{p.in_progress}</td>
              <td className="ui-num">{p.not_started}</td>
              <td className="ui-num">{p.source_changed}</td>
            </tr>
          ))}
        </tbody>
      </Table>
    </div>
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
    if (!t) return <span className="pg-mut">—</span>;
    const status = t.translation_status ?? 'not_started';
    const label = (
      <>
        <Badge tone={TONES[status]}>{STATUS_LABELS[status]}</Badge>
        {t.source_changed && (
          <Badge tone="warn" icon={<TriangleAlert size={12} className="ui-icon" aria-hidden />}>
            Source changed
          </Badge>
        )}
      </>
    );
    if (t.entry_id) {
      return (
        <Link className="tr-cell" to="/translations/$id" params={{ id: t.entry_id }}>
          {label}
        </Link>
      );
    }
    if (t.entry_exists) return <span className="pg-mut">Exists (not yours to open)</span>;
    return (
      <Button
        size="sm"
        disabled={create.isPending}
        onClick={() => create.mutate({ entry, lang: t.lang })}
        aria-label={`Create the ${t.lang} translation of ${entry.title}`}
      >
        <Plus size={14} className="ui-icon" aria-hidden />
        Create
      </Button>
    );
  }

  return (
    <>
      <h2 className="tr-h2">Entries in {source.toUpperCase()}</h2>
      {sources.isError && !sources.data ? (
        <p role="alert" className="pg-alert">
          Could not load entries.
        </p>
      ) : (
        <div className="pg-tbl pg-wide">
          <Table label={`Entries in ${source}`}>
            <thead>
              <tr>
                <th scope="col">Source</th>
                {languages.map((l) => (
                  <th key={l} scope="col">
                    {l.toUpperCase()}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody aria-busy={sources.isPlaceholderData}>
              {sources.isPending && <SkeletonRows cols={3} />}
              {rows.map((entry, i) => {
                const status = statuses[i];
                return (
                  <tr key={entry.id}>
                    <th scope="row" className="tr-src">
                      <Link className="mn-name" to="/entries/$id" params={{ id: entry.id }}>
                        {entry.title}
                      </Link>
                      <span className="pg-sub">
                        {entry.type} · {entry.status}
                      </span>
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
          </Table>
          {sources.data && rows.length === 0 && (
            <EmptyState
              title={
                sources.data.raw > 0
                  ? 'Every entry on this page is in the trash. Try the next page.'
                  : `No entries in ${source} on this page.`
              }
            />
          )}
        </div>
      )}
      <PrevNext
        label={`Page ${search.page}`}
        prevDisabled={search.page === 1}
        nextDisabled={sources.isPlaceholderData || !sources.data || sources.data.raw < TRANSLATION_PAGE_SIZE}
        onPrev={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page - 1 }) })}
        onNext={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page + 1 }) })}
      />
    </>
  );
}
