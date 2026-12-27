import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components, paths } from '../../web/src/lib/api/admin-schema';
import { api, apiFile, storedIdSegment } from './api';
import { explainRefusal } from './entry-save';

// comments_closed arrives with the comment screen (#1193); until then the admin does not read it.
type EntryLive = Omit<components['schemas']['EntryLive'], 'comments_closed'> & { comments_closed?: boolean };
// version arrives with the autosave API (#22); until then it is absent.
// terms_version arrives with Require approval (#364).
export type Entry = Omit<components['schemas']['Entry'], 'comments_closed' | 'live'> & {
  comments_closed?: boolean;
  live?: EntryLive;
  version?: number;
  terms_version?: number;
};
export type EntryInput = components['schemas']['EntryInput'];
export type EntryStatus = Entry['status'];
export type Revision = components['schemas']['Revision'];

export const PAGE_SIZES = [25, 50, 100] as const;
export type PageSize = (typeof PAGE_SIZES)[number];
export const STATUSES: readonly EntryStatus[] = ['draft', 'scheduled', 'published', 'private', 'trash'];
// The form of a content type's key; which keys exist is for the content model to say.
export const EntryTypeKey = z.string().regex(/^[a-z][a-z0-9_]*$/);
export const SORTS = [
  '-updated_at',
  'updated_at',
  '-created_at',
  'created_at',
  'title',
  '-title',
  '-publish_date',
  'publish_date',
  'scheduled_at',
] as const;
// A custom field as the API names it in `sort`: fields.starts_on.
const FieldSort = z.templateLiteral([z.enum(['', '-']), 'fields.', z.string().regex(/^[a-z][a-z0-9_]*$/)]);
// The form of a sort. Whether a type has the field, and sorts by it, is for the content model to say.
export const EntrySort = z.union([z.enum(SORTS), FieldSort]);
export type EntrySort = z.infer<typeof EntrySort>;

export type EntryReviewState = NonNullable<Entry['review_state']>;

export type EntryListFilters = {
  page: number;
  perPage: PageSize;
  type?: Entry['type'] | undefined;
  lang?: string | undefined;
  status?: EntryStatus | undefined;
  author?: string | undefined;
  tag?: string | undefined;
  category?: string | undefined;
  q?: string | undefined;
  sort?: EntrySort | undefined;
  reviewState?: EntryReviewState | undefined;
  inTrash?: boolean | undefined;
};

type EntryPageResponse = paths['/api/v1/admin/entries']['get']['responses'][200]['content']['application/json'];
export type EntryPage = Omit<EntryPageResponse, 'data'> & { data: Entry[] };

export const entryKeys = {
  all: ['entries'] as const,
  lists: () => [...entryKeys.all, 'list'] as const,
  list: (filters: EntryListFilters) => [...entryKeys.lists(), filters] as const,
  detail: (id: string) => [...entryKeys.all, 'detail', id] as const,
  revisions: (id: string) => [...entryKeys.detail(id), 'revisions'] as const,
  revision: (id: string, rev: string) => [...entryKeys.revisions(id), rev] as const,
  groups: () => [...entryKeys.all, 'group'] as const,
  group: (group: string) => [...entryKeys.groups(), group] as const,
  threads: (id: string) => [...entryKeys.detail(id), 'threads'] as const,
};

export function entryListParams(f: EntryListFilters): URLSearchParams {
  const q = new URLSearchParams({ limit: String(f.perPage), offset: String((f.page - 1) * f.perPage) });
  for (const key of ['type', 'lang', 'status', 'author', 'tag', 'category', 'q', 'sort'] as const) {
    const value = f[key];
    if (value) q.set(key, value);
  }
  if (f.reviewState) q.set('review_state', f.reviewState);
  if (f.inTrash !== undefined) q.set('in_trash', String(f.inTrash));
  return q;
}

export const entryListQuery = (filters: EntryListFilters) =>
  queryOptions({
    queryKey: entryKeys.list(filters),
    queryFn: ({ signal }) => api<EntryPage>(`/entries?${entryListParams(filters)}`, { signal }),
  });

// The same list read page after page, for a picker that keeps the pages it has.
// Each page starts after the last entry of the one before, so an entry that is
// created, edited or deleted meanwhile moves no other one off its page.
export const entryPagesQuery = (filters: Omit<EntryListFilters, 'page' | 'sort'>) =>
  infiniteQueryOptions({
    queryKey: [...entryKeys.lists(), 'pages', filters] as const,
    queryFn: ({ signal, pageParam }) => {
      const params = entryListParams({ ...filters, sort: '-created_at', page: 1 });
      if (pageParam) params.set('cursor', pageParam);
      return api<EntryPage>(`/entries?${params}`, { signal });
    },
    initialPageParam: '',
    getNextPageParam: (last) => last.next_cursor,
  });

export type LinkedEntry = components['schemas']['LinkedEntry'];

// As many ids as the API takes in one request.
const LINKS_PER_REQUEST = 50;
let batch: { ids: string[]; links: Promise<Record<string, LinkedEntry>> } | undefined;

// Asks for one more linked entry in the request that everything asked for at
// the same moment shares.
function linksWith(id: string) {
  if (!batch || batch.ids.length === LINKS_PER_REQUEST) {
    const ids: string[] = [];
    const read = async () => {
      await new Promise((resolve) => setTimeout(resolve));
      if (batch?.ids === ids) batch = undefined;
      return (await api<{ data: Record<string, LinkedEntry> }>(`/entries/links?ids=${ids.join()}`)).data;
    };
    batch = { ids, links: read() };
  }
  batch.ids.push(id);
  return batch.links;
}

// What a reference field shows of an entry it links to, and null when there is
// no such entry. An older declaration may have left any text in the field, and
// one id the API can't read refuses the whole request.
export const linkedEntryQuery = (id: string) =>
  queryOptions({
    queryKey: [...entryKeys.lists(), 'link', id] as const,
    queryFn: async () => {
      if (!z.guid().safeParse(id).success) return null;
      const key = id.toLowerCase();
      return (await linksWith(key))[key] ?? null;
    },
  });

export const entryQuery = (id: string) =>
  queryOptions({
    queryKey: entryKeys.detail(id),
    queryFn: async ({ signal }) => (await api<{ data: Entry }>(`/entries/${storedIdSegment(id)}`, { signal })).data,
  });

// The translation-status endpoint carries workflow state but not titles, so
// this reads the first 100 entries the caller can see and keeps the group's members.
export const translationsQuery = (group: string) =>
  queryOptions({
    queryKey: entryKeys.group(group),
    queryFn: async ({ signal }) => {
      const { data } = await api<{ data: Entry[] }>('/entries?limit=100', { signal });
      return data.filter((e) => e.translation_group === group);
    },
  });

export const revisionsQuery = (id: string) =>
  queryOptions({
    queryKey: entryKeys.revisions(id),
    queryFn: async ({ signal }) => (await api<{ data: Revision[] }>(`/entries/${id}/revisions`, { signal })).data,
  });

export const revisionQuery = (id: string, rev: string) =>
  queryOptions({
    queryKey: entryKeys.revision(id, rev),
    queryFn: async ({ signal }) => (await api<{ data: Revision }>(`/entries/${id}/revisions/${rev}`, { signal })).data,
    staleTime: Infinity,
  });

export function setStatus(id: string, status: Exclude<EntryStatus, 'scheduled'>) {
  return api<{ data: Entry }>(`/entries/${id}/status`, {
    method: 'POST',
    body: JSON.stringify({ status }),
  }).then((r) => r.data);
}

export function scheduleEntry(entry: Pick<Entry, 'id' | 'status'>, publishAt: string) {
  const live = entry.status === 'published';
  const body: paths['/api/v1/admin/entries/{id}/draft/schedule']['post']['requestBody']['content']['application/json'] = { publish_at: publishAt };
  return api<{ data: Entry }>(`/entries/${entry.id}/${live ? 'draft/schedule' : 'status'}`, {
    method: 'POST', body: JSON.stringify(live ? body : { ...body, status: 'scheduled' }),
  }).then((r) => r.data);
}

export function cancelScheduledDraft(id: string) {
  return api<{ data: Entry }>(`/entries/${id}/draft/schedule`, { method: 'DELETE' }).then((r) => r.data);
}

// `typist` is sent as X-CMS-User, as in saveEntry, by a form whose text a person typed.
export function createEntry(input: EntryInput, typist?: string) {
  const init = { method: 'POST', body: JSON.stringify(input), headers: { ...(typist && { 'X-CMS-User': typist }) } };
  return api<{ data: Entry }>('/entries', init).then((r) => r.data);
}

export function restoreRevision(id: string, rev: string) {
  return api<{ data: Entry }>(`/entries/${id}/revisions/${rev}/restore`, { method: 'POST' }).then(
    (r) => r.data,
    (err: unknown) => {
      throw explainRefusal(err);
    },
  );
}

// The server picks the copy's slug (<slug>-copy, -copy-2, …), copies a live
// entry's working draft, and makes the caller its author.
export function duplicateEntry(id: string) {
  return api<{ data: Entry }>(`/entries/${id}/duplicate`, { method: 'POST' }).then((r) => r.data);
}

export function exportEntry(id: string) {
  return apiFile(`/entries/${id}/export`);
}

// Up to 100 entries as Markdown files in a zip. Those the caller may no longer
// open are left out of it, and skipped counts them.
export function exportEntries(ids: string[]) {
  const body: paths['/api/v1/admin/entries/export']['post']['requestBody']['content']['application/json'] = { ids };
  return apiFile('/entries/export', { method: 'POST', body: JSON.stringify(body) }).then(({ headers, ...zip }) => ({
    ...zip,
    skipped: Number(headers.get('X-Skipped-Count') ?? 0),
  }));
}

// Creates a draft from a Markdown file. The notes say, in sentences, what the
// import changed or left out.
export function importMarkdown(file: File) {
  const body = new FormData();
  body.append('file', file);
  return api<paths['/api/v1/admin/entries/import']['post']['responses'][201]['content']['application/json']>('/entries/import', { method: 'POST', body });
}

export type BulkInput = paths['/api/v1/admin/entries/bulk']['post']['requestBody']['content']['application/json'];
export type BulkResult = paths['/api/v1/admin/entries/bulk']['post']['responses'][200]['content']['application/json']['results'][number];

// Runs one action on up to 100 entries in one request. Each entry is checked
// and written on its own, so the results say which ones failed.
export function bulkEntries(input: BulkInput) {
  return api<{ results: BulkResult[] }>('/entries/bulk', { method: 'POST', body: JSON.stringify(input) }).then((r) => r.results);
}

// Copies a published entry's working draft into the live entry. The API
// answers 428 without If-Match, and 409 when version is not the stored one.
export function publishDraft(id: string, version: number) {
  return api<{ data: Entry }>(`/entries/${id}/draft/publish`, { method: 'POST', headers: { 'If-Match': `"${version}"` } }).then(
    (r) => r.data,
  );
}

// Drops a published entry's working draft; the live entry is unchanged. Like
// publishDraft, it is made against the version the editor holds.
export function discardDraft(id: string, version: number) {
  return api<{ data: Entry }>(`/entries/${id}/draft`, { method: 'DELETE', headers: { 'If-Match': `"${version}"` } }).then(
    (r) => r.data,
  );
}
