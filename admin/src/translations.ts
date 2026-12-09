import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { createEntry, type Entry, type EntryInput } from './entries';

export type LanguageProgress = components['schemas']['LanguageProgress'];
export type TranslationProgress = components['schemas']['TranslationProgress'];
export type TranslationStatus = NonNullable<TranslationProgress['translation_status']>;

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
  sources: (lang: string, page: number) => [...translationKeys.all, 'sources', { lang, page }] as const,
  entry: (id: string) => [...translationKeys.all, 'entry', id] as const,
};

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

// A new translation starts as a draft copy of the source in the same group.
// Pass the entry from GET /entries/:id: list rows show a published entry's
// live content, not its working draft.
export function translationInput(source: Entry, lang: string): EntryInput {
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
  };
}

export function createTranslation(source: Entry, lang: string) {
  return createEntry(translationInput(source, lang));
}
