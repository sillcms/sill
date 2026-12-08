import { useQueryClient, useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { useState } from 'react';
import { EntryEditor } from '../../../editor/EntryEditor';
import { type Entry, entryQuery } from '../../../entries';

export const Route = createFileRoute('/_app/entries/$id')({
  loader: ({ context, params }) => context.queryClient.query({ ...entryQuery(params.id), staleTime: 'static' }),
  component: EntryPage,
});

function EntryPage() {
  const { id } = Route.useParams();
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

  return <EntryEditor key={`${id}:${generation}`} entry={entry} onReload={(fresh) => void reload(fresh)} />;
}
