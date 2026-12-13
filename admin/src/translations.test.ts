/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { Entry } from './entries';
import { sourceOf, type TranslationProgress, translationInput } from './translations';

const de = { lang: 'de' };
const en = { lang: 'en' };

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
  excerpt: 'Who we are',
  cover_media_id: 'm1',
};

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

test('a source without a cover gives a translation without one', () => {
  const { cover_media_id: _, ...uncovered } = source;
  expect('cover_media_id' in translationInput(uncovered, 'fr')).toBe(false);
});
