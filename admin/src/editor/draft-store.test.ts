/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { DRAFT_TTL_MS, draftDiff, pruneDrafts, readDraft, removeDraft, saveDraft } from './draft-store';
import type { EntryFormValues } from './form';

const values: EntryFormValues = {
  title: 'Saved title',
  slug: 'saved-title',
  body: [],
  seo: { title: '', description: '', canonical: '', robots: '', og_image: '', ai_usage: { search: 'follow', ai_input: 'follow', ai_train: 'follow' } },
  translation_status: '',
  cover_media_id: null,
};
const now = Date.parse('2026-12-20T10:00:00Z');

function storage(): Storage {
  localStorage.clear();
  return localStorage;
}

test('a kept draft is read back for the same user and entry only', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', { ...values, title: 'Unsaved title' }, now);
  expect(readDraft(s, 'u1', 'e1', now)?.values.title).toBe('Unsaved title');
  expect(readDraft(s, 'u2', 'e1', now)).toBeNull();
  expect(readDraft(s, 'u1', 'e2', now)).toBeNull();
  removeDraft(s, 'u1', 'e1');
  expect(readDraft(s, 'u1', 'e1', now)).toBeNull();
});

test('a draft older than a day is dropped', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', values, now);
  expect(readDraft(s, 'u1', 'e1', now + DRAFT_TTL_MS + 1)).toBeNull();
  expect(s.length).toBe(0);
});

test("signing in drops other users' drafts and expired ones, and keeps the rest", () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', values, now);
  saveDraft(s, 'u1', 'e2', values, now - DRAFT_TTL_MS - 1);
  saveDraft(s, 'u2', 'e1', values, now);
  s.setItem('sill.editor.panel', 'open');
  pruneDrafts(s, 'u1', now);
  expect(readDraft(s, 'u1', 'e1', now)).not.toBeNull();
  expect(readDraft(s, 'u1', 'e2', now)).toBeNull();
  expect(readDraft(s, 'u2', 'e1', now)).toBeNull();
  expect(s.getItem('sill.editor.panel')).toBe('open');
});

test('the difference names the title change and the other changed parts', () => {
  expect(draftDiff(values, values)).toEqual([]);
  expect(draftDiff(values, { ...values, title: 'New title', body: [{ _type: 'block' }], cover_media_id: 'm1' })).toEqual([
    'Title: “Saved title” → “New title”',
    'Body text changed',
    'Cover image changed',
  ]);
});
