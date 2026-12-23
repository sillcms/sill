import { useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { ArrowLeft, ArrowRight, PanelLeft, TriangleAlert } from 'lucide-react';
import { useState } from 'react';
import { contentModelQuery } from '../../../content-model';
import { EntryEditor } from '../../../editor/EntryEditor';
import { type Entry, entryQuery } from '../../../entries';
import { bodyLines } from '../../../pt/diff';
import { preferencesQuery } from '../../../preferences';
import { entryTranslationsQuery, sourceOf, type TranslationAlignment, translationAlignmentQuery, translationSourceQuery } from '../../../translations';
import { Badge } from '../../../ui/Badge';
import { Button } from '../../../ui/Button';
import '../../../translations.css';

export const Route = createFileRoute('/_app/translations/$id')({
  loader: ({ context, params }) =>
    Promise.all([
      context.queryClient.query({ ...entryQuery(params.id), staleTime: 'static' }),
      context.queryClient.query({ ...entryTranslationsQuery(params.id), staleTime: 'static' }),
      context.queryClient.query({ ...preferencesQuery, staleTime: 'static' }),
      context.queryClient.query(contentModelQuery),
    ]),
  component: SideBySidePage,
});

function SideBySidePage() {
  const { id } = Route.useParams();
  const queryClient = useQueryClient();
  const { data: entry } = useSuspenseQuery(entryQuery(id));
  const { data: translations } = useSuspenseQuery(entryTranslationsQuery(id));
  const sourceId = sourceOf(entry, translations);
  const alignment = useQuery({ ...translationAlignmentQuery(id, entry.version), enabled: !!sourceId });
  const [sourceOpen, setSourceOpen] = useState(false);
  // Keyed like the entry page: autosave updates the cached entry, and only a
  // reload after a conflict or a restore remounts the editor.
  const [generation, setGeneration] = useState(0);

  async function reload(fresh?: Entry) {
    if (fresh) queryClient.setQueryData(entryQuery(id).queryKey, fresh);
    else await queryClient.fetchQuery({ ...entryQuery(id), staleTime: 0 });
    setGeneration((g) => g + 1);
  }

  return (
    <div className="tl-workspace">
      <div className="tl-workspace-bar">
        <Link className="tl-back" to="/translations"><ArrowLeft size={16} aria-hidden />Translations</Link>
        <span className="tl-language-pair"><Badge>{translations[0]?.lang.toUpperCase() ?? 'Source'}</Badge><ArrowRight size={14} aria-hidden /><Badge>{entry.lang.toUpperCase()}</Badge></span>
        {alignment.data && <span className="tl-comparison-count" role="status">{alignment.data.paragraphs_total
          ? `${alignment.data.paragraphs_translated} of ${alignment.data.paragraphs_total} paragraphs differ from source`
          : 'No text paragraphs to compare'}</span>}
        <Button className="tl-source-toggle" onClick={() => setSourceOpen((open) => !open)} aria-expanded={sourceOpen} aria-controls="translation-source">
          <PanelLeft size={16} aria-hidden />{sourceOpen ? 'Hide source' : 'Show source'}
        </Button>
      </div>
      {entry.source_changed && <div className="tl-source-notice" role="status">
        <TriangleAlert size={18} aria-hidden />
        <p><strong>The source changed after this was translated.</strong> {sourceId ? 'Review the source changes, then use Mark as up to date in the Language panel.' : 'The source entry is currently unavailable to compare. Ask an editor to check it.'}</p>
      </div>}
      {alignment.isError && <div className="tl-source-notice" role="alert"><p>Could not load the translation comparison.</p><Button size="sm" onClick={() => void alignment.refetch()}>Try again</Button></div>}
      <div className="side-by-side tl-editor" data-source-open={sourceOpen}>
        <aside id="translation-source" className="source-pane" aria-labelledby="source-heading">
          <div className="tl-source-heading"><h2 id="source-heading">Source <Badge>{translations[0]?.lang.toUpperCase()}</Badge></h2><span>Read only</span></div>
          {sourceId ? <SourcePane id={sourceId} alignment={alignment.data} comparing={alignment.isPending} /> : (
            <p className="tl-source-empty">{translations[0]?.lang === entry.lang
              ? 'This entry is in the source language, so it has no source to compare with.'
              : 'There is no source entry you can open in this translation group.'}</p>
          )}
        </aside>
        <EntryEditor key={`${id}:${generation}`} entry={entry} embedded onReload={(fresh) => void reload(fresh)} />
      </div>
    </div>
  );
}

function SourcePane({ id, alignment, comparing }: { id: string; alignment: TranslationAlignment | undefined; comparing: boolean }) {
  const source = useQuery({ ...translationSourceQuery(id, alignment?.source_version), enabled: !comparing });
  if (source.isPending) return <p className="tl-source-empty">Loading the source…</p>;
  if (source.isError) return <div role="alert"><p>Could not load the source entry.</p><Button size="sm" onClick={() => void source.refetch()}>Try again</Button></div>;
  const entry = source.data;
  const seo: Record<string, unknown> = { ...entry.seo };
  const text = (key: string) => (typeof seo[key] === 'string' ? seo[key] : '');
  const comparison = alignment?.source_version === entry.version ? alignment : undefined;
  const changed = new Map(comparison?.changed_blocks?.filter((block) => block.index !== undefined).map((block) => [block.index, block.change]));
  const removed = comparison?.changed_blocks?.filter((block) => block.change === 'removed').length ?? 0;

  return (
    <>
      <Link className="tl-source-open" to="/entries/$id" params={{ id: entry.id }}>Open source entry<ArrowRight size={14} aria-hidden /></Link>
      <dl className="source-fields">
        <dt>Slug</dt><dd dir="auto">{entry.slug}</dd>
        {text('title') && <><dt>SEO title</dt><dd lang={entry.lang} dir="auto" data-changed={comparison?.seo_changed}>{text('title')}</dd></>}
        {text('description') && <><dt>SEO description</dt><dd lang={entry.lang} dir="auto" data-changed={comparison?.seo_changed}>{text('description')}</dd></>}
      </dl>
      {comparison?.seo_changed && <p className="tl-removed">Source SEO fields changed.</p>}
      {comparison?.excerpt_changed && <p className="tl-removed">The source excerpt changed.</p>}
      {comparison?.cover_changed && <p className="tl-removed">The source cover image changed.</p>}
      <h3 className="tl-source-title" lang={entry.lang} dir="auto" data-changed={comparison?.title_changed}>{entry.title}</h3>
      {entry.excerpt && <p className="tl-source-excerpt" lang={entry.lang} dir="auto" data-changed={comparison?.excerpt_changed}>{entry.excerpt}</p>}
      {removed > 0 && <p className="tl-removed">{removed} source {removed === 1 ? 'block was' : 'blocks were'} removed since the recorded version.</p>}
      <div className="source-body" lang={entry.lang}>
        {bodyLines(entry.body).map((line, i) => (
          <p key={i} dir="auto" data-changed={changed.has(i)}>
            {changed.has(i) && <span className="tl-block-change">{changed.get(i) === 'added' ? 'Added in source' : 'Changed in source'}</span>}
            {line}
          </p>
        ))}
      </div>
    </>
  );
}
