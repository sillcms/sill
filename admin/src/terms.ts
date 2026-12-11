import { mutationOptions, queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';
import { slugify } from './slug';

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
export function setEntryTerms(entryId: string, termIds: readonly string[], fetcher?: Fetcher) {
  const init = { method: 'PUT', body: JSON.stringify({ term_ids: termIds }) };
  return api<{ data: Term[] }>(`/entries/${entryId}/terms`, init, fetcher).then((r) => r.data);
}

export function fetchEntryTerms(entryId: string, fetcher?: Fetcher) {
  return api<{ data: Term[] }>(`/entries/${entryId}/terms`, {}, fetcher).then((r) => r.data);
}

// The term ids to send when the entry's terms of `taxonomy` become `ids`: its
// terms of the other taxonomy stay.
export function withTaxonomy(current: readonly Pick<Term, 'id' | 'taxonomy'>[], taxonomy: Taxonomy, ids: readonly string[]): string[] {
  return [...current.filter((t) => t.taxonomy !== taxonomy).map((t) => t.id), ...ids];
}

// The term ids to send when the entry's tags become `tagIds`: its other terms stay.
export function withTags(current: readonly Pick<Term, 'id' | 'taxonomy'>[], tagIds: readonly string[]): string[] {
  return withTaxonomy(current, 'tag', tagIds);
}

// The body that creates a term named `name` in `lang`, at the top level, with
// its slug made from the name.
export function newTermInput(taxonomy: Taxonomy, lang: string, name: string): TermInput {
  const trimmed = name.trim();
  return { taxonomy, lang, name: trimmed, slug: slugify(trimmed) };
}

// The existing term a typed name means, matched without regard to case, so
// "News" picks the tag "news" instead of creating a second one.
export function termNamed<T extends Pick<Term, 'name'>>(terms: readonly T[], name: string): T | undefined {
  const key = name.trim().toLowerCase();
  if (key === '') return undefined;
  return terms.find((t) => t.name.trim().toLowerCase() === key);
}

// What a term picker lists for the typed text `q`: up to `limit` terms the
// entry does not have whose name contains it (categories as a tree), and the
// name to offer to create when no term of the language has that name. Terms
// that have not loaded (undefined) give nothing, so a failed read never offers
// to create a term that may exist.
export function pickerOptions(
  terms: readonly AdminTerm[] | undefined,
  taxonomy: Taxonomy,
  has: readonly string[],
  q: string,
  limit = 8,
): { options: { term: AdminTerm; depth: number }[]; create: string | undefined } {
  if (terms === undefined) return { options: [], create: undefined };
  const skip = new Set(has);
  const needle = q.trim().toLowerCase();
  const rows = taxonomy === 'category' ? termTree(terms) : terms.map((term) => ({ term, depth: 0 }));
  const options = rows.filter((r) => !skip.has(r.term.id) && r.term.name.toLowerCase().includes(needle)).slice(0, limit);
  const create = needle !== '' && termNamed(terms, q) === undefined ? q.trim() : undefined;
  return { options, create };
}

// Creates a term and adds it to the entry. The terms are read again just
// before the PUT, so a term added in another tab meanwhile stays.
export async function createEntryTerm(entryId: string, input: TermInput, fetcher?: Fetcher) {
  const created = await api<{ data: TermDetail }>('/terms', { method: 'POST', body: JSON.stringify(input) }, fetcher);
  return addEntryTerm(entryId, created.data.id, fetcher);
}

// Adds one term to an entry and keeps every other term it has: read the
// entry's terms, then PUT them with the term added. An entry that already has
// the term is not written. Returns the entry's terms afterwards.
export async function addEntryTerm(entryId: string, termId: string, fetcher?: Fetcher): Promise<Term[]> {
  const current = await fetchEntryTerms(entryId, fetcher);
  if (current.some((t) => t.id === termId)) return current;
  return setEntryTerms(entryId, [...current.map((t) => t.id), termId], fetcher);
}

// Removes one term from an entry and keeps every other term it has, read just
// before the PUT. Returns the entry's terms afterwards.
export async function removeEntryTerm(entryId: string, termId: string, fetcher?: Fetcher): Promise<Term[]> {
  const current = await fetchEntryTerms(entryId, fetcher);
  if (!current.some((t) => t.id === termId)) return current;
  return setEntryTerms(
    entryId,
    current.filter((t) => t.id !== termId).map((t) => t.id),
    fetcher,
  );
}

export type EntryTermsChange = { add: string } | { remove: string } | { create: TermInput };

export const entryTermsWriteKey = (entryId: string) => [...entryTermsKey(entryId), 'write'] as const;

// One change to an entry's terms. Every picker on the entry shares the scope,
// so the writes run one at a time and each reads the terms the last one left;
// two writes in flight together would each PUT a set without the other's term.
// The pickers show their own error, so no toast.
export const entryTermsWrite = (entryId: string, fetcher?: Fetcher) =>
  mutationOptions({
    mutationKey: entryTermsWriteKey(entryId),
    scope: { id: `entry-terms:${entryId}` },
    meta: { errorToast: false },
    mutationFn: (change: EntryTermsChange) =>
      'add' in change
        ? addEntryTerm(entryId, change.add, fetcher)
        : 'remove' in change
          ? removeEntryTerm(entryId, change.remove, fetcher)
          : createEntryTerm(entryId, change.create, fetcher),
  });

// The one language every selected entry is in, or undefined when the
// selection spans languages or holds an entry whose language is not known.
export function selectionLanguage(ids: readonly string[], langOf: Readonly<Record<string, string>>): string | undefined {
  let lang: string | undefined;
  for (const id of ids) {
    const l = langOf[id];
    if (l === undefined || (lang !== undefined && l !== lang)) return undefined;
    lang = l;
  }
  return lang;
}
