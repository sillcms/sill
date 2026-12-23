import { useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { useState } from 'react';
import { z } from 'zod';
import { contentModelQuery } from '../../../content-model';
import { EntryEditor } from '../../../editor/EntryEditor';
import { type Entry, entryQuery } from '../../../entries';
import { preferencesQuery } from '../../../preferences';

// ?tab=seo opens the side panel on the SEO tab, for links from the site check.
// ?preview=on opens the live preview beside the fields.
const EntryEditorSearch = z.object({
  tab: z.enum(['seo']).optional().catch(undefined),
  preview: z.enum(['on']).optional().catch(undefined),
});

export const Route = createFileRoute('/_app/entries/$id')({
  validateSearch: EntryEditorSearch,
  loader: ({ context, params }) =>
    Promise.all([
      context.queryClient.query({ ...entryQuery(params.id), staleTime: 'static' }),
      context.queryClient.query({ ...preferencesQuery, staleTime: 'static' }),
      context.queryClient.query(contentModelQuery),
    ]),
  component: EntryPage,
});

function EntryPage() {
  const { id } = Route.useParams();
  const { tab, preview } = Route.useSearch();
  const queryClient = useQueryClient();
  const { data: entry } = useSuspenseQuery(entryQuery(id));
  // Autosave updates the cached entry, so the editor is keyed by id and a
  // counter that only a reload (after a conflict or a restore) moves.
  const [generation, setGeneration] = useState(0);

  async function reload(fresh?: Entry) {
    if (fresh) queryClient.setQueryData(entryQuery(id).queryKey, fresh);
    else await queryClient.fetchQuery({ ...entryQuery(id), staleTime: 0 });
    setGeneration((g) => g + 1);
  }

  return <EntryEditor key={`${id}:${generation}`} entry={entry} onReload={(fresh) => void reload(fresh)} openSeo={tab === 'seo'} startLivePreview={preview === 'on'} />;
}
