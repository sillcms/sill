/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { sourceOf, type TranslationProgress } from './translations';

const de = { lang: 'de' };
const en = { lang: 'en' };

test('the source is the default-language member the caller can open', () => {
  const list: TranslationProgress[] = [
    { lang: 'en', entry_exists: true, entry_id: 'en1', translation_status: 'done', source_changed: false },
    { lang: 'de', entry_exists: true, entry_id: 'de1', translation_status: 'in_progress', source_changed: true },
  ];
  expect(sourceOf(de, list)).toBe('en1');
  expect(sourceOf(en, list)).toBeUndefined();
});

test('no source when the default language has no entry, or one the caller cannot open', () => {
  expect(sourceOf(de, [{ lang: 'en', entry_exists: false, translation_status: 'not_started', source_changed: false }])).toBeUndefined();
  expect(sourceOf(de, [{ lang: 'en', entry_exists: true }])).toBeUndefined();
  expect(sourceOf(de, [])).toBeUndefined();
});
