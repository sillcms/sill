import { queryOptions } from '@tanstack/react-query';
import type { components, paths } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

// version arrives with the autosave API (#22); until then it is absent.
export type Entry = components['schemas']['Entry'] & { version?: number };
export type EntryInput = components['schemas']['EntryInput'];
export type EntryStatus = Entry['status'];
export type Revision = components['schemas']['Revision'];
export type SiteSettings = components['schemas']['SiteSettings'];

export const PAGE_SIZES = [25, 50, 100] as const;
export type PageSize = (typeof PAGE_SIZES)[number];
export const STATUSES: readonly EntryStatus[] = ['draft', 'scheduled', 'published', 'private', 'trash'];
export const TYPES: readonly Entry['type'][] = ['post', 'page'];
export const SORTS = [
  '-updated_at',
  'updated_at',
  '-created_at',
  'created_at',
  'title',
  '-title',
  '-publish_date',
  'publish_date',
] as const;
export type EntrySort = (typeof SORTS)[number];

export type EntryListFilters = {
  page: number;
  perPage: PageSize;
  type?: Entry['type'] | undefined;
  lang?: string | undefined;
  status?: EntryStatus | undefined;
  author?: string | undefined;
  tag?: string | undefined;
  q?: string | undefined;
  sort?: EntrySort | undefined;
};

export type EntryPage =
  paths['/api/v1/admin/entries']['get']['responses'][200]['content']['application/json'];

export const entryKeys = {
  all: ['entries'] as const,
  lists: () => [...entryKeys.all, 'list'] as const,
  list: (filters: EntryListFilters) => [...entryKeys.lists(), filters] as const,
  detail: (id: string) => [...entryKeys.all, 'detail', id] as const,
  revisions: (id: string) => [...entryKeys.detail(id), 'revisions'] as const,
  revision: (id: string, rev: string) => [...entryKeys.revisions(id), rev] as const,
  group: (group: string) => [...entryKeys.all, 'group', group] as const,
};

export function entryListParams(f: EntryListFilters): URLSearchParams {
  const q = new URLSearchParams({ limit: String(f.perPage), offset: String((f.page - 1) * f.perPage) });
  for (const key of ['type', 'lang', 'status', 'author', 'tag', 'q', 'sort'] as const) {
    const value = f[key];
    if (value) q.set(key, value);
  }
  return q;
}

export const entryListQuery = (filters: EntryListFilters) =>
  queryOptions({
    queryKey: entryKeys.list(filters),
    queryFn: ({ signal }) => api<EntryPage>(`/entries?${entryListParams(filters)}`, { signal }),
  });

export const entryQuery = (id: string) =>
  queryOptions({
    queryKey: entryKeys.detail(id),
    queryFn: async ({ signal }) => (await api<{ data: Entry }>(`/entries/${id}`, { signal })).data,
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

export const settingsQuery = queryOptions({
  queryKey: ['settings'],
  queryFn: async ({ signal }) => (await api<{ data: SiteSettings }>('/settings', { signal })).data,
  staleTime: 5 * 60_000,
  // Only roles with settings.manage may read it; the others fall back to the
  // languages seen on entries.
  retry: false,
});

export function setStatus(id: string, status: EntryStatus, publishAt?: string) {
  return api<{ data: Entry }>(`/entries/${id}/status`, {
    method: 'POST',
    body: JSON.stringify(publishAt ? { status, publish_at: publishAt } : { status }),
  }).then((r) => r.data);
}

export function createEntry(input: EntryInput) {
  return api<{ data: Entry }>('/entries', { method: 'POST', body: JSON.stringify(input) }).then((r) => r.data);
}

export function restoreRevision(id: string, rev: string) {
  return api<{ data: Entry }>(`/entries/${id}/revisions/${rev}/restore`, { method: 'POST' }).then((r) => r.data);
}

// A copy is a new draft in the same language with "-copy" on the slug; the
// server answers 409 if that slug is taken and the editor can rename first.
// The server picks the copy's slug (<slug>-copy, -copy-2, …), copies a live
// entry's working draft, and makes the caller its author.
export function duplicateEntry(id: string) {
  return api<{ data: Entry }>(`/entries/${id}/duplicate`, { method: 'POST' }).then((r) => r.data);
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
