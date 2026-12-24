import { useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute, Link } from '@tanstack/react-router';
import { useState } from 'react';
import { z } from 'zod';
import { sessionQuery } from '../../../api';
import { can } from '../../../capabilities';
import { contentModelQuery, contentType, visibleFields } from '../../../content-model';
import { NewEntryForm } from '../../../editor/NewEntryForm';
import { EntryTypeKey } from '../../../entries';
import { useContentLanguage } from '../../../shell/Shell';
import { EmptyState, Page } from '../../../ui/Page';

export const Route = createFileRoute('/_app/entries/new')({
  validateSearch: z.object({ type: EntryTypeKey.optional().catch(undefined) }),
  loader: ({ context }) => context.queryClient.query(contentModelQuery),
  component: NewEntryPage,
});

function NewEntryPage() {
  const { type: key } = Route.useSearch();
  return <NewEntryOfType key={key} typeKey={key} />;
}

// Keeps the type it opened with, so a deploy that removes the type does not
// take away the form and what was typed in it.
function NewEntryOfType({ typeKey }: { typeKey: string | undefined }) {
  const { data: model } = useSuspenseQuery(contentModelQuery);
  const { data: session } = useSuspenseQuery(sessionQuery);
  const lang = useContentLanguage();
  const [type] = useState(() => contentType(model, typeKey));
  if (!type || !can(session, 'entries:create')) {
    return (
      <Page>
        <EmptyState title={type ? `You can't create ${type.plural}.` : 'There is no such content type.'}>
          <Link to="/entries">All entries</Link>
        </EmptyState>
      </Page>
    );
  }
  return <NewEntryForm type={type} fields={visibleFields(type, session)} lang={lang} />;
}
