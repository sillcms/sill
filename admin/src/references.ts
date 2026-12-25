import { queryOptions, useQuery } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, storedIdSegment } from './api';
import { type Entry, entryKeys } from './entries';
import { entryCount } from './entry-list';

export type Reference = components['schemas']['Reference'];
export type ReferencePage = components['schemas']['ReferencePage'];

// What links to an entry. Other entries and menus change that, so it is read
// again each time it is shown, and the entry's own address decides it, so a new
// slug asks anew.
export const referencesQuery = (entry: Pick<Entry, 'id' | 'slug'>) =>
  queryOptions({
    queryKey: [...entryKeys.all, 'references', entry.id, entry.slug] as const,
    queryFn: ({ signal }) => api<ReferencePage>(`/entries/${storedIdSegment(entry.id)}/references?limit=100`, { signal }),
    staleTime: 0,
    refetchOnMount: 'always',
  });

export type EntryLinkPage = components['schemas']['EntryLinkPage'];
export type EntryLink = components['schemas']['EntryLink'];

// Under the lists, which every write to an entry reads again: it can change
// where a link leads.
const linkKeys = [...entryKeys.lists(), 'links'] as const;
const LINKS_FRESH = 60_000;

const entryLinksQuery = (id: string) =>
  queryOptions({
    queryKey: [...linkKeys, 'saved', id] as const,
    queryFn: ({ signal }) => api<EntryLinkPage>(`/entries/${storedIdSegment(id)}/links?limit=100`, { signal }),
    staleTime: LINKS_FRESH,
  });

const linkTargetQuery = (href: string) =>
  queryOptions({
    queryKey: [...linkKeys, 'target', href] as const,
    queryFn: async ({ signal }) => (await api<{ data: EntryLink }>(`/entries/link-target?${new URLSearchParams({ href })}`, { signal })).data,
    staleTime: LINKS_FRESH,
  });

// Where the address of a link in an entry leads. One request answers for the
// entry's saved links; an address that is not among them is asked for by itself.
export function useLinkTarget(entryId: string, href: string) {
  const links = useQuery(entryLinksQuery(entryId));
  const saved = links.data?.data.find((link) => link.href === href);
  const typed = useQuery({ ...linkTargetQuery(href), enabled: !links.isFetching && !saved });
  return { target: saved ?? typed.data, failed: !saved && typed.isError };
}

export type LinkCount = { entries: number; menus: number };

// "2 entries and 1 menu", and nothing for none.
export function countText({ entries, menus }: LinkCount): string {
  return [entries > 0 && entryCount(entries), menus > 0 && (menus === 1 ? '1 menu' : `${menus} menus`)].filter(Boolean).join(' and ');
}

// Who links to an entry, without the entries in `leaving`, which go to the
// trash with it. The API lists menus first, so a page that is cut short has
// them all. Past the first page, one of `leaving` can't be told from another
// entry, so with any of them only that page is counted and `checked` says how
// much of the list it was.
export function linkedFrom(page: ReferencePage, leaving: readonly string[] = []) {
  const shown = page.data.filter((r) => !leaving.includes(r.id));
  const menus = page.data.filter((r) => r.kind === 'menu').length;
  const checked = leaving.length > 0 && page.total > page.data.length ? { rows: page.data.length, of: page.total } : undefined;
  const total = checked ? shown.length : page.total - (page.data.length - shown.length);
  const hidden: LinkCount = { entries: page.restricted_entries, menus: page.restricted_menus };
  return { shown, total, checked, hidden, all: { entries: total - menus + hidden.entries, menus: menus + hidden.menus } };
}

export type LinkedFrom = ReturnType<typeof linkedFrom>;

export function isLinked({ all }: LinkedFrom): boolean {
  return all.entries + all.menus > 0;
}
