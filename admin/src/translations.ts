import { type QueryClient, queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher, whileOwnedBy } from './api';
import { contentModelQuery, type ContentType, contentType } from './content-model';
import { createEntry, type Entry, type EntryInput, entryQuery } from './entries';
import { pageOwner } from './session-expiry';

export type LanguageProgress = components['schemas']['LanguageProgress'];
export type TranslationProgress = components['schemas']['TranslationProgress'];
export type TranslationStatus = NonNullable<TranslationProgress['translation_status']>;
export type TranslationGroup = components['schemas']['TranslationGroupOverview'];
export type TranslationAlignment = components['schemas']['TranslationAlignment'];
export type TranslationState = TranslationStatus | 'missing' | 'restricted' | 'source_changed' | 'draft';
export type TranslationFilters = {
  page: number;
  type?: Entry['type'] | undefined;
  missing?: string | undefined;
  source_changed?: boolean | undefined;
};

export function translationState(t: TranslationProgress): TranslationState {
  if (!t.entry_exists) return 'missing';
  if (!t.entry_id) return 'restricted';
  if (t.source_changed) return 'source_changed';
  if (t.translation_status === 'done' || t.translation_status === 'needs_review') return t.translation_status;
  if (t.status === 'draft') return 'draft';
  return t.translation_status ?? 'not_started';
}

export const TRANSLATION_PAGE_SIZE = 20;

export const STATUS_LABELS: Record<TranslationStatus, string> = {
  not_started: 'Not started',
  in_progress: 'In progress',
  needs_review: 'Needs review',
  done: 'Done',
};

export const translationKeys = {
  all: ['translations'] as const,
  summary: () => [...translationKeys.all, 'summary'] as const,
  overview: (filters: TranslationFilters) => [...translationKeys.all, 'overview', filters] as const,
  alignment: (id: string, version?: number) => [...translationKeys.all, 'alignment', id, version] as const,
  source: (id: string, version?: number) => [...translationKeys.all, 'source', id, version] as const,
  sources: (lang: string, page: number) => [...translationKeys.all, 'sources', { lang, page }] as const,
  entry: (id: string) => [...translationKeys.all, 'entry', id] as const,
};

export function translationListParams(filters: TranslationFilters): URLSearchParams {
  const params = new URLSearchParams({ limit: String(TRANSLATION_PAGE_SIZE), offset: String((filters.page - 1) * TRANSLATION_PAGE_SIZE) });
  if (filters.type) params.set('type', filters.type);
  if (filters.missing) params.set('missing', filters.missing);
  if (filters.source_changed !== undefined) params.set('source_changed', String(filters.source_changed));
  return params;
}

export const translationSourceQuery = (id: string, version?: number) =>
  queryOptions({
    queryKey: translationKeys.source(id, version),
    queryFn: async ({ signal }) => (await api<{ data: Entry }>(`/entries/${id}`, { signal })).data,
  });

export const translationAlignmentQuery = (id: string, version?: number) =>
  queryOptions({
    queryKey: translationKeys.alignment(id, version),
    queryFn: async ({ signal }) => (await api<{ data: TranslationAlignment }>(`/entries/${id}/translation/progress`, { signal })).data,
    retry: false,
  });

export const translationOverviewQuery = (filters: TranslationFilters) =>
  queryOptions({
    queryKey: translationKeys.overview(filters),
    queryFn: async ({ signal }) => (await api<{ data: TranslationGroup[] }>(`/translations?${translationListParams(filters)}`, { signal })).data,
    retry: false,
  });

// Lists every language, default first, so the first item is the source language.
export const translationSummaryQuery = queryOptions({
  queryKey: translationKeys.summary(),
  queryFn: async ({ signal }) => (await api<{ data: LanguageProgress[] }>('/translations/summary', { signal })).data,
  // Editors and administrators only; a 403 is an answer, not a hiccup.
  retry: false,
});

// Active languages only, default first.
export const entryTranslationsQuery = (id: string) =>
  queryOptions({
    queryKey: translationKeys.entry(id),
    queryFn: async ({ signal }) => (await api<{ data: TranslationProgress[] }>(`/entries/${id}/translations`, { signal })).data,
  });

// Trashed sources are dropped after paging, so `raw` (the page length before
// that) decides whether a next page exists.
export const sourceEntriesQuery = (lang: string, page: number) =>
  queryOptions({
    queryKey: translationKeys.sources(lang, page),
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({
        lang,
        limit: String(TRANSLATION_PAGE_SIZE),
        offset: String((page - 1) * TRANSLATION_PAGE_SIZE),
      });
      const { data } = await api<{ data: Entry[] }>(`/entries?${q}`, { signal });
      return { data: data.filter((e) => e.status !== 'trash'), raw: data.length };
    },
  });

// The source entry for a translation, when the editor can open it: the
// default-language member of the group, unless that is the entry itself.
export function sourceOf(entry: Pick<Entry, 'lang'>, translations: readonly TranslationProgress[]): string | undefined {
  const source = translations[0];
  if (!source || source.lang === entry.lang) return undefined;
  return source.entry_id;
}

// The entry that an entry's shared custom fields follow: the default-language
// member of the group, which the list starts with. One in the trash follows
// any translation outside it instead. A translation of another type has other
// fields, so it is never the one. Undefined for the entry the others follow,
// and for a group without a default-language one of the type: the API then decides.
export function sharedSource(entry: Pick<Entry, 'lang' | 'status' | 'type'>, translations: readonly TranslationProgress[] = []): TranslationProgress | undefined {
  const others = translations.filter((t) => t.entry_exists && t.type === entry.type && t.lang !== entry.lang);
  const live = others.filter((t) => t.status !== 'trash');
  if (entry.status === 'trash' && live.length > 0) return live[0];
  return (entry.status === 'trash' ? others : live).find((t) => t === translations[0]);
}

// A new translation starts as a draft copy of the source in the same group.
// Pass the entry from GET /entries/:id: list rows show a published entry's
// live content, not its working draft. Of the custom fields only those with a
// value per language go along; the API takes the shared ones from the source.
export function translationInput(source: Entry, lang: string, type?: ContentType): EntryInput {
  const own = (type?.fields ?? []).flatMap((f) => {
    const value = source.fields?.[f.key];
    return f.translatable && value !== undefined ? [[f.key, value] as const] : [];
  });
  return {
    type: source.type,
    lang,
    slug: source.slug,
    title: source.title,
    body: source.body,
    seo: source.seo,
    translation_group: source.translation_group,
    ...(source.excerpt !== undefined && { excerpt: source.excerpt }),
    ...(source.cover_media_id !== undefined && { cover_media_id: source.cover_media_id }),
    ...(own.length > 0 && { fields: Object.fromEntries(own) }),
  };
}

export async function markTranslationUpToDate(id: string, fetcher?: Fetcher): Promise<Entry> {
  return (await api<{ data: Entry }>(`/entries/${id}/translation/up-to-date`, { method: 'POST' }, fetcher)).data;
}

// Copies the entry as the server has it now into a new translation.
export async function createTranslation(client: QueryClient, id: string, lang: string): Promise<Entry> {
  const owner = pageOwner.get();
  const reads = Promise.all([client.fetchQuery({ ...entryQuery(id), staleTime: 0 }), client.query(contentModelQuery)]);
  const [source, model] = await reads.finally(() => whileOwnedBy(owner));
  return createEntry(translationInput(source, lang, contentType(model, source.type)));
}
