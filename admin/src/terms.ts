import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type AdminTerm = components['schemas']['AdminTerm'];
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

export function createTerm(input: TermInput) {
  return api<{ data: AdminTerm }>('/terms', { method: 'POST', body: JSON.stringify(input) }).then((r) => r.data);
}

export function updateTerm(id: string, input: TermInput) {
  return api<{ data: AdminTerm; redirect: TermRedirect | null }>(`/terms/${id}`, {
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
