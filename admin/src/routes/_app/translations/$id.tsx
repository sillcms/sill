import { useQuery, useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { useState } from 'react';
import { EntryEditor } from '../../../editor/EntryEditor';
import { type Entry, entryQuery } from '../../../entries';
import { bodyLines } from '../../../pt/diff';
import { entryTranslationsQuery, sourceOf } from '../../../translations';

export const Route = createFileRoute('/_app/translations/$id')({
  loader: ({ context, params }) =>
    Promise.all([
      context.queryClient.query({ ...entryQuery(params.id), staleTime: 'static' }),
      context.queryClient.query({ ...entryTranslationsQuery(params.id), staleTime: 'static' }),
    ]),
  component: SideBySidePage,
});

function SideBySidePage() {
  const { id } = Route.useParams();
  const queryClient = useQueryClient();
  const { data: entry } = useSuspenseQuery(entryQuery(id));
  const { data: translations } = useSuspenseQuery(entryTranslationsQuery(id));
  const sourceId = sourceOf(entry, translations);
  // Keyed like the entry page: autosave updates the cached entry, and only a
  // reload after a conflict or a restore remounts the editor.
  const [generation, setGeneration] = useState(0);

  async function reload(fresh?: Entry) {
    if (fresh) queryClient.setQueryData(entryQuery(id).queryKey, fresh);
    else await queryClient.fetchQuery({ ...entryQuery(id), staleTime: 0 });
    setGeneration((g) => g + 1);
  }

  return (
    <div className="side-by-side">
      <aside className="source-pane" aria-labelledby="source-heading">
        <p>
          <Link to="/translations">← Translations</Link>
        </p>
        {sourceId ? (
          <SourcePane id={sourceId} />
        ) : (
          <>
            <h2 id="source-heading">Source</h2>
            <p>
              {translations[0]?.lang === entry.lang
                ? 'This entry is in the source language, so it has no source to compare with.'
                : 'There is no source entry you can open in this translation group.'}
            </p>
          </>
        )}
      </aside>
      <EntryEditor key={`${id}:${generation}`} entry={entry} embedded onReload={(fresh) => void reload(fresh)} />
    </div>
  );
}

function SourcePane({ id }: { id: string }) {
  const source = useQuery(entryQuery(id));
  if (source.isPending) return <p>Loading the source…</p>;
  if (source.isError) return <p role="alert">Could not load the source entry.</p>;
  const entry = source.data;
  const seo: Record<string, unknown> = { ...entry.seo };
  const text = (key: string) => (typeof seo[key] === 'string' ? seo[key] : '');

  return (
    <>
      <h2 id="source-heading">
        Source ({entry.lang}){' '}
        <Link to="/entries/$id" params={{ id: entry.id }} className="hint">
          open
        </Link>
      </h2>
      <dl className="source-fields">
        <dt>Title</dt>
        <dd lang={entry.lang}>{entry.title}</dd>
        <dt>Slug</dt>
        <dd>{entry.slug}</dd>
        {text('title') && (
          <>
            <dt>SEO title</dt>
            <dd lang={entry.lang}>{text('title')}</dd>
          </>
        )}
        {text('description') && (
          <>
            <dt>SEO description</dt>
            <dd lang={entry.lang}>{text('description')}</dd>
          </>
        )}
      </dl>
      <h3>Body</h3>
      <div className="source-body" lang={entry.lang}>
        {bodyLines(entry.body).map((line, i) => (
          <p key={i}>{line}</p>
        ))}
      </div>
    </>
  );
}
