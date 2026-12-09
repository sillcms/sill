import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';

export type Redirect = components['schemas']['Redirect'];
export type RedirectInput = components['schemas']['RedirectInput'];
export type RedirectSaved = components['schemas']['RedirectSaved'];
export type RedirectTotals = components['schemas']['RedirectTotals'];
export type NotFound = components['schemas']['NotFound'];
export type RedirectTabCounts = components['schemas']['RedirectTabCounts'];
export type RedirectStatus = RedirectInput['status'];

export const PAGE_SIZE = 50;
export const REDIRECT_STATUSES: readonly RedirectStatus[] = [301, 302, 307, 410, 451];
export const MATCH_KINDS: readonly Redirect['match_kind'][] = ['exact', 'pattern'];

// The API reads a :name segment or a final /* in a source as pattern syntax
// and has no escape, so a logged 404 path can turn into a pattern.
export function isPatternSource(source: string): boolean {
  const segments = source.split('/');
  return segments.at(-1) === '*' || segments.some((seg) => seg.startsWith(':'));
}

// Mirrors the roles that hold redirects:manage on the server; the session
// carries the role but not its capabilities.
export function canManageRedirects(role: string): boolean {
  return role === 'editor' || role === 'administrator';
}

export type RedirectListFilters = {
  page: number;
  q?: string | undefined;
  match?: Redirect['match_kind'] | undefined;
  type?: RedirectStatus | undefined;
};

export type NotFoundListFilters = {
  page: number;
  q?: string | undefined;
  new?: boolean | undefined;
  ignored?: boolean | undefined;
  bots?: boolean | undefined;
};

export const redirectKeys = {
  all: ['redirects'] as const,
  lists: () => [...redirectKeys.all, 'list'] as const,
  list: (filters: RedirectListFilters) => [...redirectKeys.lists(), filters] as const,
  counts: () => [...redirectKeys.all, 'counts'] as const,
  notFound: () => [...redirectKeys.all, 'not-found'] as const,
  notFoundList: (filters: NotFoundListFilters) => [...redirectKeys.notFound(), filters] as const,
};

function pageParams(page: number): URLSearchParams {
  return new URLSearchParams({ limit: String(PAGE_SIZE), offset: String((page - 1) * PAGE_SIZE) });
}

export function redirectListPath(f: RedirectListFilters): string {
  const q = pageParams(f.page);
  if (f.q) q.set('q', f.q);
  if (f.match) q.set('match', f.match);
  if (f.type) q.set('type', String(f.type));
  return `/redirects?${q}`;
}

export function notFoundListPath(f: NotFoundListFilters): string {
  const q = pageParams(f.page);
  if (f.q) q.set('q', f.q);
  for (const key of ['new', 'ignored', 'bots'] as const) {
    if (f[key]) q.set(key, 'true');
  }
  return `/not-found?${q}`;
}

export const redirectListQuery = (filters: RedirectListFilters) =>
  queryOptions({
    queryKey: redirectKeys.list(filters),
    queryFn: ({ signal }) => api<{ data: Redirect[]; totals: RedirectTotals }>(redirectListPath(filters), { signal }),
  });

export const notFoundListQuery = (filters: NotFoundListFilters) =>
  queryOptions({
    queryKey: redirectKeys.notFoundList(filters),
    queryFn: async ({ signal }) => (await api<{ data: NotFound[] }>(notFoundListPath(filters), { signal })).data,
  });

export const redirectCountsQuery = queryOptions({
  queryKey: redirectKeys.counts(),
  queryFn: async ({ signal }) => (await api<{ data: RedirectTabCounts }>('/redirects/counts', { signal })).data,
});

// id undefined creates the redirect; otherwise it replaces the one with that id.
export function saveRedirect(id: string | undefined, input: RedirectInput, fetcher?: Fetcher) {
  return api<RedirectSaved>(
    id ? `/redirects/${id}` : '/redirects',
    { method: id ? 'PUT' : 'POST', body: JSON.stringify(input) },
    fetcher,
  );
}

export function deleteRedirect(id: string, fetcher?: Fetcher) {
  return api<void>(`/redirects/${id}`, { method: 'DELETE' }, fetcher);
}

// The bulk endpoint takes the path in the body, so a path with slashes never
// has to survive escaping inside the URL.
export function ignoreNotFound(path: string, fetcher?: Fetcher) {
  return api<{ data: { ignored: number } }>(
    '/not-found/ignore',
    { method: 'POST', body: JSON.stringify({ paths: [path] }) },
    fetcher,
  );
}

export function markNotFoundSeen(fetcher?: Fetcher) {
  return api<void>('/not-found/seen', { method: 'POST' }, fetcher);
}
