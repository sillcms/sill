import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import { api } from './api';
import { COLUMN_IDS } from './entry-list';
import { SORTS, STATUSES, TYPES } from './entries';

// What a view remembers about the entries list. Every field is optional, so a
// view saved before a filter existed still opens.
export const ViewConfig = z.object({
  type: z.enum(TYPES).optional().catch(undefined),
  lang: z.string().min(1).optional().catch(undefined),
  status: z.enum(STATUSES).optional().catch(undefined),
  author: z.uuid().optional().catch(undefined),
  tag: z.uuid().optional().catch(undefined),
  q: z.string().min(1).optional().catch(undefined),
  sort: z.enum(SORTS).optional().catch(undefined),
  columns: z
    .array(z.object({ id: z.enum(COLUMN_IDS), shown: z.boolean() }))
    .optional()
    .catch(undefined),
});

export type ViewConfig = z.infer<typeof ViewConfig>;

const EntryView = z.object({
  id: z.uuid(),
  name: z.string(),
  shared: z.boolean(),
  can_edit: z.boolean(),
  config: z.unknown().transform((raw) => ViewConfig.parse(raw ?? {})),
});

export type EntryView = z.infer<typeof EntryView>;

const ViewList = z.object({
  data: z.object({ views: z.array(EntryView), default_view_id: z.uuid().nullable() }),
});

export const entryViewKeys = { all: ['entry-views'] as const };

export const entryViewsQuery = queryOptions({
  queryKey: entryViewKeys.all,
  queryFn: async ({ signal }) => ViewList.parse(await api<unknown>('/entry-views', { signal })).data,
});

export type ViewInput = { name: string; shared?: boolean; config: ViewConfig };

export async function createEntryView(input: ViewInput): Promise<EntryView> {
  const body = await api<unknown>('/entry-views', { method: 'POST', body: JSON.stringify(input) });
  return z.object({ data: EntryView }).parse(body).data;
}

export async function updateEntryView(id: string, input: ViewInput): Promise<void> {
  await api(`/entry-views/${id}`, { method: 'PUT', body: JSON.stringify(input) });
}

export async function deleteEntryView(id: string): Promise<void> {
  await api(`/entry-views/${id}`, { method: 'DELETE' });
}

export async function setDefaultEntryView(id: string | null): Promise<void> {
  await api('/entry-views/default', { method: 'PUT', body: JSON.stringify({ view_id: id }) });
}
