/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { Entry } from '../entries';
import { EntryFormSchema, formValues, toInput } from './form';

const entry: Entry = {
  id: 'e1',
  type: 'post',
  lang: 'en',
  slug: 'hello',
  title: 'Hello',
  translation_group: 'g1',
  status: 'draft',
  body: [],
  seo: { title: 'Old', robots: 'noindex' },
  created_at: '',
  updated_at: '',
  comments_closed: false,
  version: 1,
  translation_status: 'done',
  source_changed: false,
  excerpt: '',
};
// The API passes through SEO keys this version of the schema does not know.
Object.assign(entry.seo, { custom: 1 });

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
  const values = formValues({ ...entry, cover_media_id: 'm1' });
  expect(toInput(entry, values).cover_media_id).toBe('m1');
  values.cover_media_id = null;
  expect(toInput(entry, values).cover_media_id).toBeNull();
  expect(formValues(entry).cover_media_id).toBeNull();
});

function withAIUsage(ai_usage: Record<string, boolean>): Entry {
  const seo = { ...entry.seo, ai_usage };
  return { ...entry, seo };
}

test('AI usage reads the stored choices and writes only the uses that do not follow the site', () => {
  const withUsage = withAIUsage({ ai_train: false, search: true });
  const values = formValues(withUsage);
  expect(values.seo.ai_usage).toEqual({ search: 'allow', ai_input: 'follow', ai_train: 'block' });
  values.seo.ai_usage.search = 'follow';
  expect(Reflect.get(toInput(withUsage, values).seo ?? {}, 'ai_usage')).toEqual({ ai_train: false });
});

test('Follow the site on every use removes seo.ai_usage instead of storing the site value', () => {
  const withUsage = withAIUsage({ ai_train: false });
  const values = formValues(withUsage);
  values.seo.ai_usage.ai_train = 'follow';
  expect(Object.hasOwn(toInput(withUsage, values).seo ?? {}, 'ai_usage')).toBe(false);
  expect(Object.hasOwn(toInput(entry, formValues(entry)).seo ?? {}, 'ai_usage')).toBe(false);
});

test('the focus keyword goes out as typed, empty clears it, and its limit is 100 characters', () => {
  const values = formValues({ ...entry, focus_keyword: 'sourdough' });
  expect(values.focus_keyword).toBe('sourdough');
  values.focus_keyword = '';
  expect(toInput(entry, values).focus_keyword).toBe('');
  expect(formValues(entry).focus_keyword).toBe('');
  // Counted in characters, not in bytes or UTF-16 units.
  expect(EntryFormSchema.safeParse({ ...values, focus_keyword: ` ${'🍞'.repeat(100)} ` }).success).toBe(true);
  expect(EntryFormSchema.safeParse({ ...values, focus_keyword: 'a'.repeat(101) }).success).toBe(false);
});

test('the comments choice reads the entry and goes out with the save', () => {
  const values = formValues({ ...entry, comments_closed: true });
  expect(values.comments_closed).toBe(true);
  expect(toInput(entry, values).comments_closed).toBe(true);
  values.comments_closed = false;
  expect(toInput(entry, values).comments_closed).toBe(false);
});
