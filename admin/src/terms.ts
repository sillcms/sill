import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';

export type AdminTerm = components['schemas']['AdminTerm'];
export type Term = components['schemas']['Term'];
export type TermDetail = components['schemas']['TermDetail'];
export type TermInput = components['schemas']['TermInput'];
export type TermMergeResult = components['schemas']['TermMergeResult'];
export type TermRedirect = components['schemas']['TermRedirect'];
export type Taxonomy = AdminTerm['taxonomy'];

export const TAXONOMIES: readonly Taxonomy[] = ['category', 'tag'];
export const TERM_PAGE_SIZE = 100;

export type TermListFilters = {
  taxonomy: Taxonomy;
  page: number;
  lang?: string | undefined;
  q?: string | undefined;
};

export const termKeys = {
  all: ['terms'] as const,
  lists: () => [...termKeys.all, 'list'] as const,
  list: (filters: TermListFilters) => [...termKeys.lists(), filters] as const,
  every: (taxonomy: Taxonomy, lang: string) => [...termKeys.lists(), 'every', taxonomy, lang] as const,
};

export const termListQuery = (filters: TermListFilters) =>
  queryOptions({
    queryKey: termKeys.list(filters),
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({
        taxonomy: filters.taxonomy,
        limit: String(TERM_PAGE_SIZE),
        offset: String((filters.page - 1) * TERM_PAGE_SIZE),
      });
      if (filters.lang) q.set('lang', filters.lang);
      if (filters.q) q.set('q', filters.q);
      return api<{ data: AdminTerm[]; total: number }>(`/terms?${q}`, { signal });
    },
  });

// Every term of one taxonomy and language, for pickers: read page by page up
// to the total the server reports.
export const everyTermQuery = (taxonomy: Taxonomy, lang: string) =>
  queryOptions({
    queryKey: termKeys.every(taxonomy, lang),
    queryFn: ({ signal }) => fetchEveryTerm(taxonomy, lang, signal),
  });

export async function fetchEveryTerm(taxonomy: Taxonomy, lang: string, signal?: AbortSignal, fetcher?: Fetcher) {
  const all: AdminTerm[] = [];
  for (;;) {
    const q = new URLSearchParams({ taxonomy, lang, limit: String(TERM_PAGE_SIZE), offset: String(all.length) });
    const page = await api<{ data: AdminTerm[]; total: number }>(`/terms?${q}`, signal ? { signal } : {}, fetcher);
    all.push(...page.data);
    if (page.data.length === 0 || all.length >= page.total) return all;
  }
}

export function createTerm(input: TermInput) {
  return api<{ data: TermDetail }>('/terms', { method: 'POST', body: JSON.stringify(input) }).then((r) => r.data);
}

export function updateTerm(id: string, input: TermInput) {
  return api<{ data: TermDetail; redirect: TermRedirect | null }>(`/terms/${id}`, {
    method: 'PUT',
    body: JSON.stringify(input),
  });
}

export function deleteTerm(id: string) {
  return api<void>(`/terms/${id}`, { method: 'DELETE' });
}

export function mergeTerm(id: string, intoId: string) {
  return api<{ data: TermMergeResult }>(`/terms/${id}/merge`, {
    method: 'POST',
    body: JSON.stringify({ into_id: intoId }),
  }).then((r) => r.data);
}

// Orders terms as a tree: each term follows its parent, children keep the
// list's order. A term whose parent is not in the list is shown at the top
// level, so a paged or filtered list still shows every row.
export function termTree(terms: readonly AdminTerm[]): { term: AdminTerm; depth: number }[] {
  const ids = new Set(terms.map((t) => t.id));
  const children = new Map<string, AdminTerm[]>();
  for (const t of terms) {
    const parent = t.parent_id && ids.has(t.parent_id) ? t.parent_id : '';
    children.set(parent, [...(children.get(parent) ?? []), t]);
  }
  const out: { term: AdminTerm; depth: number }[] = [];
  function walk(parent: string, depth: number) {
    for (const t of children.get(parent) ?? []) {
      out.push({ term: t, depth });
      walk(t.id, depth + 1);
    }
  }
  walk('', 0);
  return out;
}

export const entryTermsKey = (entryId: string) => ['entries', 'detail', entryId, 'terms'] as const;

export const entryTermsQuery = (entryId: string) =>
  queryOptions({
    queryKey: entryTermsKey(entryId),
    queryFn: async ({ signal }) => (await api<{ data: Term[] }>(`/entries/${entryId}/terms`, { signal })).data,
  });

// PUT replaces every term on the entry, categories included, so the caller
// sends the whole set.
export function setEntryTerms(entryId: string, termIds: string[]) {
  return api<{ data: Term[] }>(`/entries/${entryId}/terms`, {
    method: 'PUT',
    body: JSON.stringify({ term_ids: termIds }),
  }).then((r) => r.data);
}

// The term ids to send when the entry's tags become `tagIds`: its other terms stay.
export function withTags(current: readonly Pick<Term, 'id' | 'taxonomy'>[], tagIds: readonly string[]): string[] {
  return [...current.filter((t) => t.taxonomy !== 'tag').map((t) => t.id), ...tagIds];
}
