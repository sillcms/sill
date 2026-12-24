import { mutationOptions, type QueryClient, queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { ApiError, api, type Fetcher, whileOwnedBy } from './api';
import type { ContentModel } from './content-model';
import { entryKeys } from './entries';
import { explainRefusal } from './entry-save';
import { pageOwner } from './session-expiry';
import { slugify } from './slug';

export type AdminTerm = components['schemas']['AdminTerm'];
export type Term = components['schemas']['Term'];
export type TermDetail = components['schemas']['TermDetail'];
export type TermInput = components['schemas']['TermInput'];
export type TermMergeResult = components['schemas']['TermMergeResult'];
export type TermRedirect = components['schemas']['TermRedirect'];
export type Taxonomy = Pick<components['schemas']['ContentTaxonomy'], 'key' | 'label' | 'singular' | 'plural' | 'nested'>;

const CATEGORY: Taxonomy = { key: 'category', label: 'Categories', singular: 'category', plural: 'categories', nested: true };
const TAG: Taxonomy = { key: 'tag', label: 'Tags', singular: 'tag', plural: 'tags', nested: false };

// Category and tag, which every site has and the model does not list, then the
// taxonomies the code declares: all of them, or those that cover `type`.
export function taxonomies(model: ContentModel | undefined, type?: string): Taxonomy[] {
  const declared = model?.taxonomies ?? [];
  return [CATEGORY, TAG, ...(type === undefined ? declared : declared.filter((t) => t.types.includes(type)))];
}

// The taxonomy with `key`; categories when the site has none with it.
export function taxonomyNamed(model: ContentModel | undefined, key: string): Taxonomy {
  return taxonomies(model).find((t) => t.key === key) ?? CATEGORY;
}

export const TERM_PAGE_SIZE = 100;

export type TermListFilters = {
  taxonomy: string;
  page: number;
  lang?: string | undefined;
  q?: string | undefined;
};

export const termKeys = {
  all: ['terms'] as const,
  lists: () => [...termKeys.all, 'list'] as const,
  list: (filters: TermListFilters) => [...termKeys.lists(), filters] as const,
  every: (taxonomy: string, lang: string) => [...termKeys.lists(), 'every', taxonomy, lang] as const,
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
export const everyTermQuery = (taxonomy: string, lang: string) =>
  queryOptions({
    queryKey: termKeys.every(taxonomy, lang),
    queryFn: ({ signal }) => fetchEveryTerm(taxonomy, lang, signal),
  });

export async function fetchEveryTerm(taxonomy: string, lang: string, signal?: AbortSignal, fetcher?: Fetcher) {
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

// An entry's terms and the version that names them.
type EntryTerms = { data: Term[]; version: string };

// PUT replaces every term on the entry, categories included, so the caller
// sends the whole set. The server refuses it with 409 when the terms are no
// longer at `version`. `typist` is sent as X-CMS-User, as in saveEntry.
export function setEntryTerms(entryId: string, termIds: readonly string[], version: string, fetcher?: Fetcher, typist?: string) {
  const init = { method: 'PUT', body: JSON.stringify({ term_ids: termIds, version }), headers: { ...(typist && { 'X-CMS-User': typist }) } };
  return api<EntryTerms>(`/entries/${entryId}/terms`, init, fetcher).then(
    (r) => r.data,
    (err: unknown) => {
      throw explainRefusal(err);
    },
  );
}

export function fetchEntryTerms(entryId: string, fetcher?: Fetcher) {
  return api<EntryTerms>(`/entries/${entryId}/terms`, {}, fetcher);
}

// Reads the entry's terms and PUTs what `edit` makes of them; undefined
// writes nothing. Another tab that wrote in between makes the PUT fail with
// 409, so the terms are read again and the edit retried once. A lost or
// server-side answer leaves the outcome unknown: the terms are read again, and
// the edit is repeated only while nobody else has written, so it never undoes a
// newer change. Returns the entry's terms afterwards.
async function editEntryTerms(
  entryId: string,
  edit: (current: readonly Term[]) => string[] | undefined,
  fetcher?: Fetcher,
  typist?: string,
  onUnanswered?: () => void,
): Promise<Term[]> {
  const owner = pageOwner.get();
  let unanswered: { version: string; err: unknown } | undefined;
  for (let writes = 0; ; writes++) {
    const current = await fetchEntryTerms(entryId, fetcher).finally(() => whileOwnedBy(owner));
    const next = edit(current.data);
    if (next === undefined) return current.data;
    if (unanswered && (writes > 1 || current.version !== unanswered.version)) throw unanswered.err;
    try {
      return await setEntryTerms(entryId, next, current.version, fetcher, typist);
    } catch (err) {
      const answered = err instanceof ApiError && err.status < 500;
      if (answered && (writes > 0 || err.status !== 409 || err.problem.code === 'user_changed')) throw err;
      unanswered = answered ? undefined : { version: current.version, err };
      if (unanswered) onUnanswered?.();
    }
  }
}

// Adds the terms marked true to an entry, takes off those marked false and
// keeps every other term it has. onUnanswered runs when a write may have been
// stored without an answer.
export function changeEntryTerms(
  entryId: string,
  changes: ReadonlyMap<string, boolean>,
  fetcher?: Fetcher,
  typist?: string,
  onUnanswered?: () => void,
): Promise<Term[]> {
  return editEntryTerms(
    entryId,
    (current) => {
      const ids = current.map((t) => t.id);
      const next = withChanges(ids, changes);
      return next.length === ids.length && next.every((id) => ids.includes(id)) ? undefined : next;
    },
    fetcher,
    typist,
    onUnanswered,
  );
}

export function withChanges(ids: readonly string[], changes: ReadonlyMap<string, boolean>): string[] {
  const added = [...changes].filter(([id, on]) => on && !ids.includes(id)).map(([id]) => id);
  return [...ids.filter((id) => changes.get(id) !== false), ...added];
}

// The term ids to send when the entry's terms of `taxonomy` become `ids`: its
// terms of every other taxonomy stay.
export function withTaxonomy(current: readonly Pick<Term, 'id' | 'taxonomy'>[], taxonomy: string, ids: readonly string[]): string[] {
  return [...current.filter((t) => t.taxonomy !== taxonomy).map((t) => t.id), ...ids];
}

// The term ids to send when the entry's tags become `tagIds`: its other terms stay.
export function withTags(current: readonly Pick<Term, 'id' | 'taxonomy'>[], tagIds: readonly string[]): string[] {
  return withTaxonomy(current, 'tag', tagIds);
}

// The body that creates a term named `name` in `lang`, at the top level, with
// its slug made from the name.
export function newTermInput(taxonomy: string, lang: string, name: string): TermInput {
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
// entry does not have whose name contains it (as a tree when `nested`), and the
// name to offer to create when no term of the language has that name. Terms
// that have not loaded (undefined) give nothing, so a failed read never offers
// to create a term that may exist.
export function pickerOptions(
  terms: readonly AdminTerm[] | undefined,
  nested: boolean,
  has: readonly string[],
  q: string,
  limit = 8,
): { options: { term: AdminTerm; depth: number }[]; create: string | undefined } {
  if (terms === undefined) return { options: [], create: undefined };
  const skip = new Set(has);
  const needle = q.trim().toLowerCase();
  const rows = nested ? termTree(terms) : terms.map((term) => ({ term, depth: 0 }));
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

// Adds one term to an entry and keeps every other term it has. An entry that
// already has the term is not written. Returns the entry's terms afterwards.
export function addEntryTerm(entryId: string, termId: string, fetcher?: Fetcher): Promise<Term[]> {
  return editEntryTerms(
    entryId,
    (current) => (current.some((t) => t.id === termId) ? undefined : [...current.map((t) => t.id), termId]),
    fetcher,
  );
}

// Removes one term from an entry and keeps every other term it has. Returns
// the entry's terms afterwards.
export function removeEntryTerm(entryId: string, termId: string, fetcher?: Fetcher): Promise<Term[]> {
  return editEntryTerms(
    entryId,
    (current) => (current.some((t) => t.id === termId) ? current.filter((t) => t.id !== termId).map((t) => t.id) : undefined),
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

// Stores the terms a write left and refetches the entry: on a published entry
// the write may have started a working draft, which the editor's draft actions
// and review state read from the entry.
export function entryTermsWritten(client: QueryClient, entryId: string, next: Term[]) {
  client.setQueryData(entryTermsKey(entryId), next);
  return client.invalidateQueries({ queryKey: entryKeys.detail(entryId), exact: true });
}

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

export type TermSeo = components['schemas']['TermSeo'];

// Each term's position becomes its index in `termIds`. Terms left out keep
// their old position and can tie with listed ones, so send the whole list.
export function moveTerms(termIds: readonly string[], fetcher?: Fetcher) {
  return api<void>('/terms/move', { method: 'POST', body: JSON.stringify({ term_ids: termIds }) }, fetcher);
}

export function bulkDeleteTerms(termIds: readonly string[], fetcher?: Fetcher) {
  return api<void>('/terms/bulk-delete', { method: 'POST', body: JSON.stringify({ term_ids: termIds }) }, fetcher);
}

// Returns only the translations it created; a term that already has one in
// `lang` is skipped.
export function bulkTranslateTerms(termIds: readonly string[], lang: string, fetcher?: Fetcher) {
  return api<{ data: Term[] }>(
    '/terms/bulk-translate',
    { method: 'POST', body: JSON.stringify({ term_ids: termIds, lang }) },
    fetcher,
  ).then((r) => r.data);
}

// The ids of `terms` (one taxonomy and language, in position order) after
// `id` swaps places with its previous or next sibling, or null when it has
// none on that side. Siblings share a parent, so a category moves within its
// branch and the tree keeps its shape.
export function reorderTerms(
  terms: readonly Pick<AdminTerm, 'id' | 'parent_id'>[],
  id: string,
  direction: 'up' | 'down',
): string[] | null {
  const at = terms.findIndex((t) => t.id === id);
  if (at < 0) return null;
  const parent = terms[at]?.parent_id ?? '';
  const step = direction === 'up' ? -1 : 1;
  for (let i = at + step; i >= 0 && i < terms.length; i += step) {
    if ((terms[i]?.parent_id ?? '') !== parent) continue;
    const ids = terms.map((t) => t.id);
    [ids[at], ids[i]] = [ids[i] ?? id, id];
    return ids;
  }
  return null;
}

// A term's seo as stored: older terms can hold a non-string value in any field.
export type StoredSeo = { [K in keyof TermSeo]?: unknown };

// The seo object to save from the edit form. Other robots directives
// (nofollow, for one) are kept; only the noindex token is added or removed.
export function termSeo(stored: StoredSeo, values: { title: string; description: string; noindex: boolean }): TermSeo {
  const robots = seoText(stored.robots)
    .split(',')
    .map((d) => d.trim())
    .filter((d) => d !== '' && d.toLowerCase() !== 'noindex');
  if (values.noindex) robots.unshift('noindex');
  return { ...stored, title: values.title.trim(), description: values.description.trim(), robots: robots.join(', ') };
}

export function isNoindex(seo: StoredSeo): boolean {
  return seoText(seo.robots).toLowerCase().includes('noindex');
}

// Older terms can hold a non-string SEO value; the form treats it as empty.
export function seoText(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

// Whether a finished Move may put focus back on the moved row: only when
// focus fell to the page (the button was disabled) or is still on the button
// that started the move, and no dialog is open.
export function mayRestoreFocus(focus: { onBody: boolean; move?: string | undefined; dialogOpen: boolean }, start: string): boolean {
  return !focus.dialogOpen && (focus.onBody || focus.move === start);
}

// The languages a selection can be translated into: the site's active
// languages, less every language a selected term is already in.
export function translateTargets(siteLangs: readonly string[], selectedLangs: readonly string[]): string[] {
  const own = new Set(selectedLangs);
  return siteLangs.filter((l) => !own.has(l));
}

// The selected ids still on the page, so a row deleted or merged on its own
// drops out of the selection.
export function presentIds(selected: readonly string[], rows: readonly Pick<AdminTerm, 'id'>[]): string[] {
  const ids = new Set(rows.map((t) => t.id));
  return selected.filter((id) => ids.has(id));
}
