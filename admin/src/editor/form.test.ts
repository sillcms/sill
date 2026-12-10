/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { Entry } from '../entries';
import { EntryFormSchema, formValues, toInput } from './form';

const entry = {
  id: 'e1',
  type: 'post',
  lang: 'en',
  slug: 'hello',
  title: 'Hello',
  translation_group: 'g1',
  status: 'draft',
  body: [],
  seo: { title: 'Old', robots: 'noindex', custom: 1 },
  created_at: '',
  updated_at: '',
} as unknown as Entry;

test('toInput keeps unknown SEO keys and drops emptied fields', () => {
  const values = formValues(entry);
  values.seo.title = '';
  values.seo.description = 'New';
  expect(toInput(entry, values).seo as Record<string, unknown>).toEqual({ robots: 'noindex', custom: 1, description: 'New' });
});

test('toInput sends translation_status only when one was picked', () => {
  const values = formValues(entry);
  expect('translation_status' in toInput(entry, values)).toBe(false);
  values.translation_status = 'done';
  expect(toInput(entry, values).translation_status).toBe('done');
});

test('the schema follows the server limits', () => {
  const ok = formValues(entry);
  expect(EntryFormSchema.safeParse(ok).success).toBe(true);
  expect(EntryFormSchema.safeParse({ ...ok, slug: 'Bad Slug' }).success).toBe(false);
  expect(EntryFormSchema.safeParse({ ...ok, title: '   ' }).success).toBe(false);
  // 250 two-byte letters: 500 bytes passes, 251 does not.
  expect(EntryFormSchema.safeParse({ ...ok, title: 'é'.repeat(250) }).success).toBe(true);
  expect(EntryFormSchema.safeParse({ ...ok, title: 'é'.repeat(251) }).success).toBe(false);
  expect(EntryFormSchema.safeParse({ ...ok, seo: { ...ok.seo, canonical: '//evil.example' } }).success).toBe(false);
  expect(EntryFormSchema.safeParse({ ...ok, seo: { ...ok.seo, og_image: 'https://cdn.example/a.png' } }).success).toBe(true);
});

test('the cover goes out as set, and null clears it', () => {
  const values = formValues({ ...entry, cover_media_id: 'm1' } as Entry);
  expect(toInput(entry, values).cover_media_id).toBe('m1');
  values.cover_media_id = null;
  expect(toInput(entry, values).cover_media_id).toBeNull();
  expect(formValues(entry).cover_media_id).toBeNull();
});
