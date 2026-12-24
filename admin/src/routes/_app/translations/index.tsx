import { keepPreviousData, useMutation, useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { ArrowRight, FileText, Plus, TriangleAlert } from 'lucide-react';
import { z } from 'zod';
import { ApiError, sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { contentModelQuery, typeLabel } from '../../../content-model';
import { entryKeys, entryQuery, EntryTypeKey } from '../../../entries';
import { invalidateEntryWrites } from '../../../nav';
import {
  createTranslation,
  type LanguageProgress,
  STATUS_LABELS,
  TRANSLATION_PAGE_SIZE,
  type TranslationFilters,
  type TranslationGroup,
  type TranslationProgress,
  translationKeys,
  translationOverviewQuery,
  type TranslationState,
  translationState,
  translationSummaryQuery,
} from '../../../translations';
import { Badge, type BadgeTone } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import { EmptyState, LoadError, Page, PageHeader, PrevNext, SkeletonRows } from '../../../ui/Page';
import { Select } from '../../../ui/Select';
import { Table } from '../../../ui/Table';
import '../../../translations.css';

const TranslationSearch = z.object({
  page: z.number().int().positive().default(1).catch(1),
  type: EntryTypeKey.optional().catch(undefined),
  missing: z.string().trim().min(1).optional().catch(undefined),
  source_changed: z.boolean().optional().catch(undefined),
});

export const Route = createFileRoute('/_app/translations/')({
  validateSearch: TranslationSearch,
  component: TranslationsPage,
});

const LABELS: Record<TranslationState, string> = {
  ...STATUS_LABELS,
  done: 'Up to date',
  missing: 'Missing',
  restricted: 'Restricted',
  source_changed: 'Source changed',
  draft: 'Draft',
};
const TONES: Record<TranslationState, BadgeTone> = {
  not_started: 'default', in_progress: 'info', needs_review: 'vio', done: 'ok',
  missing: 'default', restricted: 'default', source_changed: 'warn', draft: 'info',
};

function TranslationsPage() {
  const { data: me } = useSuspenseQuery(sessionQuery);
  const allowed = can(me, 'entries:edit_any');
  const summary = useQuery({ ...translationSummaryQuery, enabled: allowed });
  return (
    <Page className="tl-page">
      <PageHeader title="Translations" sub="Track each language and find translations that need attention." />
      {!allowed ? (
        <p role="alert" className="pg-alert">The translation overview is for editors and administrators. Open an entry to see its translations.</p>
      ) : summary.isPending ? (
        <div className="pg-tbl" aria-busy="true">
          <Table label="Loading translation progress"><tbody><SkeletonRows cols={3} rows={3} /></tbody></Table>
        </div>
      ) : summary.isError ? (
        summary.error instanceof ApiError && summary.error.status === 403 ? (
          <p role="alert" className="pg-alert">The translation overview is for editors and administrators. Open an entry to see its translations.</p>
        ) : <LoadError what="translation progress" onRetry={() => void summary.refetch()} />
      ) : summary.data.length === 0 ? (
        <EmptyState title="No active languages">Enable languages in Settings before translating content.</EmptyState>
      ) : <TranslationOverview summary={summary.data} />}
    </Page>
  );
}

function TranslationOverview({ summary }: { summary: LanguageProgress[] }) {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const overview = useQuery({ ...translationOverviewQuery(search), placeholderData: keepPreviousData });
  const { data: model } = useQuery(contentModelQuery);
  const types = (model?.types ?? []).map((type) => ({ value: type.key, label: type.label }));
  const unlisted = search.type && !types.some((type) => type.value === search.type) ? [{ value: search.type, label: typeLabel(model, search.type) }] : [];
  const typeOptions = [{ value: 'all', label: 'All content types' }, ...types, ...unlisted];
  const rows = overview.data ?? [];
  const defaultLanguage = summary[0]?.lang;
  const names = new Map(rows[0]?.languages.map((language) => [language.lang, language.name]));
  const name = (code: string) => names.get(code) ?? code.toUpperCase();
  const filtered = !!(search.type || search.missing || search.source_changed !== undefined);
  const update = (changes: Partial<TranslationFilters>) => void navigate({ search: (prev) => ({ ...prev, ...changes, page: 1 }) });
  const clear = () => void navigate({ search: { page: 1 } });
  const create = useMutation({
    mutationFn: async ({ id, lang }: { id: string; lang: string; group: string }) =>
      createTranslation(await queryClient.fetchQuery(entryQuery(id)), lang, await queryClient.query(contentModelQuery)),
    onSuccess: (created, { group }) => {
      void queryClient.invalidateQueries({ queryKey: translationKeys.all });
      void queryClient.invalidateQueries({ queryKey: entryKeys.group(group) });
      invalidateEntryWrites(queryClient);
      void navigate({ to: '/translations/$id', params: { id: created.id } });
    },
  });

  function cell(group: TranslationGroup, translation: TranslationProgress, sourceId?: string) {
    const state = translationState(translation);
    if (state === 'restricted') return <span className="tl-restricted">Not available to your account</span>;
    if (translation.lang === defaultLanguage && translation.entry_id) return <Badge>Source</Badge>;
    const badge = <Badge tone={TONES[state]} icon={state === 'source_changed' ? <TriangleAlert size={12} aria-hidden /> : undefined}>{LABELS[state]}</Badge>;
    if (translation.entry_id) return (
      <Link className="tl-cell-link" to="/translations/$id" params={{ id: translation.entry_id }} aria-label={`${LABELS[state]}: ${translation.name} translation of ${translation.title ?? 'this entry'}`}>
        {badge}<ArrowRight size={14} aria-hidden />
      </Link>
    );
    return (
      <div className="tl-cell-missing">
        {badge}
        {sourceId && <Button size="sm" disabled={create.isPending || overview.isPlaceholderData}
          aria-label={`Translate into ${translation.name}`}
          onClick={() => create.mutate({ id: sourceId, lang: translation.lang, group: group.translation_group })}>
          <Plus size={14} aria-hidden />Translate
        </Button>}
      </div>
    );
  }

  return (
    <>
      {summary.length > 1 ? (
        <div className="tl-progress" aria-label="Language progress">
          {summary.slice(1).map((progress) => (
            <section className="tl-progress-item" key={progress.lang} aria-label={`${name(progress.lang)} progress`}>
              <div className="tl-progress-heading"><h2><bdi>{name(progress.lang)}</bdi></h2><Badge>{progress.lang.toUpperCase()}</Badge></div>
              <p className="tl-progress-count"><strong>{progress.done} <span>of {progress.total}</span></strong> marked done</p>
              <progress value={progress.done} max={progress.total || 1} aria-label={`${name(progress.lang)} translations marked done`} />
              <p className="tl-progress-detail">{progress.not_started} not started · {progress.source_changed} source changed</p>
              <p className="tl-progress-detail">Across all content: {progress.in_progress} in progress · {progress.needs_review} need review</p>
              <Button size="sm" variant="ghost" aria-label={`Find entries missing in ${name(progress.lang)}`} onClick={() => update({ missing: progress.lang, source_changed: undefined })}>Find missing<ArrowRight size={14} aria-hidden /></Button>
            </section>
          ))}
        </div>
      ) : <EmptyState title="Add another language to start translating">An administrator can enable additional languages in Settings.</EmptyState>}
      <div className="tl-filters" aria-label="Translation filters">
        <Select label="Content type" value={search.type ?? 'all'} onValueChange={(type) => update({ type: type === 'all' ? undefined : type })}
          options={typeOptions} />
        <Select label="Missing in" value={search.missing ?? 'all'} onValueChange={(missing) => update({ missing: missing === 'all' ? undefined : missing })}
          options={[{ value: 'all', label: 'Any language' }, ...summary.map((language) => ({ value: language.lang, label: name(language.lang) }))]} />
        <Select label="Source changes" value={search.source_changed === undefined ? 'all' : String(search.source_changed)}
          onValueChange={(changed) => update({ source_changed: changed === 'all' ? undefined : changed === 'true' })}
          options={[{ value: 'all', label: 'All source states' }, { value: 'true', label: 'Source changed' }, { value: 'false', label: 'Source unchanged' }]} />
        {filtered && <Button variant="ghost" onClick={clear}>Clear filters</Button>}
      </div>
      <p className="tl-results" role="status">{overview.isPending || overview.isPlaceholderData ? 'Loading entries…' : `${rows.length} ${rows.length === 1 ? 'entry' : 'entries'} on this page`}</p>
      {create.isError && <div className="pg-alert" role="alert">
        <p>{create.error instanceof ApiError && create.error.status === 409
          ? 'This translation conflicts with existing content. Refresh the list, or open the source entry to check its translations and slug.'
          : 'Could not start the translation. Refresh the list and try again.'}</p>
        <Button size="sm" onClick={() => { create.reset(); void overview.refetch(); }}>Refresh list</Button>
      </div>}
      {overview.isError ? <LoadError what="translations" onRetry={() => void overview.refetch()} /> : (
        <div className="pg-tbl tl-matrix" role="region" aria-label="Translation entries" tabIndex={0}>
          <Table label="Entries and their translations">
            <thead><tr><th scope="col">Entry</th>{summary.map((language) => (
              <th scope="col" key={language.lang}><span className="tl-language-heading"><bdi>{name(language.lang)}</bdi>{language.lang === defaultLanguage && <Badge>Default</Badge>}</span></th>
            ))}</tr></thead>
            <tbody aria-busy={overview.isPending || overview.isPlaceholderData}>
              {overview.isPending && <SkeletonRows cols={summary.length + 1} rows={4} />}
              {rows.map((group) => {
                const source = group.languages.find((language) => language.entry_id);
                return <tr key={group.translation_group}>
                  <th scope="row" className="tl-entry">
                    {source?.entry_id ? <Link to="/entries/$id" params={{ id: source.entry_id }}><FileText size={16} aria-hidden /><bdi>{source.title || 'Untitled'}</bdi></Link> : <span>Entry unavailable</span>}
                    <span className="tl-entry-meta">{typeLabel(model, group.type)}{source && source.lang !== defaultLanguage && ` · Original in ${source.lang.toUpperCase()}`}</span>
                  </th>
                  {summary.map((language) => {
                    const translation = group.languages.find((item) => item.lang === language.lang);
                    return <td key={language.lang}>{translation ? cell(group, translation, source?.entry_id) : <span className="pg-mut">Unavailable</span>}</td>;
                  })}
                </tr>;
              })}
            </tbody>
          </Table>
          {!overview.isPending && rows.length === 0 && <EmptyState title={filtered ? 'No entries match these filters' : 'No entries on this page'}>
            {filtered ? <Button onClick={clear}>Clear filters</Button> : 'New content will appear here with its translations.'}
          </EmptyState>}
        </div>
      )}
      <div className="tl-legend" aria-label="Translation states"><Badge tone="ok">Up to date</Badge><Badge tone="info">Draft / in progress</Badge><Badge tone="vio">Needs review</Badge><Badge tone="warn">Source changed</Badge><Badge>Missing</Badge></div>
      <PrevNext label={`Page ${search.page}`} prevDisabled={search.page === 1 || overview.isPlaceholderData}
        nextDisabled={overview.isPlaceholderData || overview.isError || !overview.data || rows.length < TRANSLATION_PAGE_SIZE}
        onPrev={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page - 1 }) })}
        onNext={() => void navigate({ search: (prev) => ({ ...prev, page: prev.page + 1 }) })} />
    </>
  );
}
