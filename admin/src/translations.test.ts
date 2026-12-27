/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { Entry } from './entries';
import { EVENT_TYPE } from './test-content-model';
import { markTranslationUpToDate, sharedSource, sourceOf, type TranslationProgress, translationInput, translationListParams, translationState } from './translations';

const de = { lang: 'de' };
const en = { lang: 'en' };
const de1 = { lang: 'de', status: 'draft', type: 'page' } as const;

test('the source is the default-language member the caller can open', () => {
  const list: TranslationProgress[] = [
    { lang: 'en', name: 'English', entry_exists: true, entry_id: 'en1', translation_status: 'done', source_changed: false },
    { lang: 'de', name: 'Deutsch', entry_exists: true, entry_id: 'de1', translation_status: 'in_progress', source_changed: true },
  ];
  expect(sourceOf(de, list)).toBe('en1');
  expect(sourceOf(en, list)).toBeUndefined();
});

test('no source when the default language has no entry, or one the caller cannot open', () => {
  expect(sourceOf(de, [{ lang: 'en', name: 'English', entry_exists: false, translation_status: 'not_started', source_changed: false }])).toBeUndefined();
  expect(sourceOf(de, [{ lang: 'en', name: 'English', entry_exists: true }])).toBeUndefined();
  expect(sourceOf(de, [])).toBeUndefined();
});

test('shared fields follow the default-language entry, and one in the trash follows a translation outside it', () => {
  const item = (lang: string, status: Entry['status'], type = 'event'): TranslationProgress => ({ lang, name: lang, entry_exists: true, entry_id: `${lang}1`, status, type });
  const followed = (lang: string, status: Entry['status'], list: TranslationProgress[]) => sharedSource({ lang, status, type: 'event' }, list)?.entry_id;
  const live = [item('en', 'draft'), item('de', 'draft')];
  expect(followed('de', 'draft', live)).toBe('en1');
  expect(followed('en', 'draft', live)).toBeUndefined();
  const trashedDefault = [item('en', 'trash'), item('de', 'draft')];
  expect(followed('en', 'trash', trashedDefault)).toBe('de1');
  expect(followed('de', 'draft', trashedDefault)).toBeUndefined();
  const allTrashed = [item('en', 'trash'), item('de', 'trash')];
  expect(followed('de', 'trash', allTrashed)).toBe('en1');
  expect(followed('en', 'trash', allTrashed)).toBeUndefined();
  expect(sharedSource(de1, undefined)).toBeUndefined();
  // In a group of two types, the other type's entries have other fields.
  expect(followed('de', 'draft', [item('en', 'draft', 'page'), item('de', 'draft')])).toBeUndefined();
  expect(followed('en', 'trash', [item('en', 'trash'), item('de', 'draft', 'page'), item('fr', 'draft')])).toBe('fr1');
});

const source: Entry = {
  id: 'en1',
  type: 'page',
  slug: 'about',
  lang: 'en',
  translation_group: 'g1',
  status: 'published',
  title: 'About us',
  body: [{ _type: 'block' }],
  seo: { title: 'About' },
  created_at: '',
  updated_at: '',
  version: 3,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: 'Who we are',
  cover_media_id: 'm1',
};

test('marking a translation current uses the metadata endpoint with CSRF, without rewriting content', async () => {
  const requests: Array<{ url: string; method: string | undefined; csrf: string | null; body: BodyInit | null | undefined }> = [];
  await markTranslationUpToDate('de1', async (url, init) => {
    requests.push({ url, method: init.method, csrf: new Headers(init.headers).get('X-CMS-CSRF'), body: init.body });
    return Response.json({ data: { ...source, id: 'de1', lang: 'de' } });
  });
  expect(requests).toEqual([{ url: '/api/v1/admin/entries/de1/translation/up-to-date', method: 'POST', csrf: '1', body: undefined }]);
});

test('a translation copies the source content into its group in the new language', () => {
  expect(translationInput(source, 'fr')).toEqual({
    type: 'page',
    lang: 'fr',
    slug: 'about',
    title: 'About us',
    body: [{ _type: 'block' }],
    seo: { title: 'About' },
    translation_group: 'g1',
    excerpt: 'Who we are',
    cover_media_id: 'm1',
  });
});

test('a translation of a declared type takes the custom fields each language has its own value for', () => {
  const event = { ...source, type: 'event', fields: { venue: 'Hall', starts_on: '2027-01-31', gone: 'x' } };
  expect(translationInput(event, 'fr', EVENT_TYPE).fields).toEqual({ venue: 'Hall' });
  expect('fields' in translationInput({ ...event, fields: { starts_on: '2027-01-31' } }, 'fr', EVENT_TYPE)).toBe(false);
});

test('a translation starts without the focus keyword, which is in the language of the source', () => {
  expect('focus_keyword' in translationInput({ ...source, focus_keyword: 'about' }, 'fr')).toBe(false);
});

test('a source without a cover gives a translation without one', () => {
  const { cover_media_id: _, ...uncovered } = source;
  expect('cover_media_id' in translationInput(uncovered, 'fr')).toBe(false);
});

test('overview filters and pagination are sent to the group endpoint, including false', () => {
  const params = translationListParams({ page: 3, type: 'page', missing: 'ar', source_changed: false });
  expect(Object.fromEntries(params)).toEqual({ limit: '20', offset: '40', type: 'page', missing: 'ar', source_changed: 'false' });
  expect(Object.fromEntries(translationListParams({ page: 1 }))).toEqual({ limit: '20', offset: '0' });
});

test('missing and restricted translations never look complete or expose an edit action', () => {
  expect(translationState({ lang: 'ar', name: 'Arabic', entry_exists: false, translation_status: 'not_started' })).toBe('missing');
  expect(translationState({ lang: 'ar', name: 'Arabic', entry_exists: true })).toBe('restricted');
});

test('source changes take precedence over completion and draft publication status', () => {
  const translated: TranslationProgress = { lang: 'ar', name: 'Arabic', entry_exists: true, entry_id: 'ar1', status: 'draft', translation_status: 'done' };
  expect(translationState(translated)).toBe('done');
  expect(translationState({ ...translated, source_changed: true })).toBe('source_changed');
  expect(translationState({ ...translated, translation_status: 'in_progress' })).toBe('draft');
  expect(translationState({ ...translated, translation_status: 'needs_review' })).toBe('needs_review');
  expect(translationState({ ...translated, status: 'published', translation_status: 'in_progress' })).toBe('in_progress');
});
