/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { changedFields, clearAllDrafts, DRAFT_TTL_MS, type DraftInput, draftDiff, planRestore, pruneDrafts, readDraft, removeDraft, saveDraft } from './draft-store';
import { BlockedStorage, FullStorage } from '../storage-fakes';
import type { Profile } from '../api';
import type { EntryFormValues } from './form';

const values: EntryFormValues = {
  title: 'Saved title',
  slug: 'saved-title',
  body: [],
  seo: { title: '', description: '', canonical: '', robots: '', og_image: '', ai_usage: { search: 'follow', ai_input: 'follow', ai_train: 'follow' } },
  translation_status: '',
  cover_media_id: null,
};
const u1 = { id: 'u1', impersonation: null };
const now = Date.parse('2026-12-20T10:00:00Z');

const kept = (v: EntryFormValues = values, base: EntryFormValues = values): DraftInput => ({ base, values: v });

function storage(): Storage {
  clearAllDrafts(null);
  localStorage.clear();
  return localStorage;
}

test('a kept draft is read back for the same user and entry only', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept({ ...values, title: 'Unsaved title' }), now);
  expect(readDraft(s, 'u1', 'e1', now)?.values.title).toBe('Unsaved title');
  expect(readDraft(s, 'u2', 'e1', now)).toBeNull();
  expect(readDraft(s, 'u1', 'e2', now)).toBeNull();
  removeDraft(s, 'u1', 'e1');
  expect(readDraft(s, 'u1', 'e1', now)).toBeNull();
});

test('a draft older than a day is dropped', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept(), now);
  expect(readDraft(s, 'u1', 'e1', now + DRAFT_TTL_MS + 1)).toBeNull();
  expect(s.length).toBe(0);
});

test("signing in drops other users' drafts and expired ones, and keeps the rest", () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept(), now);
  saveDraft(s, 'u1', 'e2', kept(), now - DRAFT_TTL_MS - 1);
  saveDraft(s, 'u2', 'e1', kept(), now);
  s.setItem('sill.editor.panel', 'open');
  pruneDrafts(s, u1, now);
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

const edited = { ...values, title: 'My title' };
const draftOf = (extra: Partial<DraftInput> = {}) => ({ savedAt: now, ...kept(edited), ...extra });

test('a restore lays only the editor\'s changed fields over the entry as saved now', () => {
  const newer = { ...values, body: [{ _type: 'block', _key: 'n' }] };
  const plan = planRestore(newer, draftOf());
  expect(plan?.conflicts).toEqual([]);
  expect(plan?.replaceNewer).toEqual({ title: 'My title' });
  expect(plan?.lines).toEqual(['Title: “Saved title” → “My title”']);
});

test('a field someone else saved after the editor opened is a conflict, kept unless the user replaces it', () => {
  const newer = { ...values, title: 'Their title', body: [{ _type: 'block', _key: 'n' }] };
  const plan = planRestore(newer, draftOf());
  expect(plan?.conflicts).toEqual(['Title']);
  // The body was not the editor's change: neither choice touches it.
  expect(plan?.keepNewer).toEqual({});
  expect(plan?.replaceNewer).toEqual({ title: 'My title' });
});

test('comment text alone is worth restoring, and an unchanged draft is not', () => {
  expect(planRestore(values, { savedAt: now, ...kept() })).toBeNull();
  const comments = { replies: { t1: 'A reply' } };
  expect(planRestore(values, { savedAt: now, ...kept(), comments })?.lines).toEqual(['Comment text']);
});

test('a full or blocked storage leaves the draft readable from memory', () => {
  const full = new FullStorage();
  expect(saveDraft(full, 'u1', 'e1', kept(edited), now)).toBe(false);
  expect(readDraft(full, 'u1', 'e1', now)?.values.title).toBe('My title');
  expect(readDraft(null, 'u1', 'e1', now)?.values.title).toBe('My title');
  removeDraft(full, 'u1', 'e1');
  expect(readDraft(full, 'u1', 'e1', now)).toBeNull();
});

test('a newer draft whose write failed wins over an older stored copy', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept({ ...values, title: 'Older' }), now);
  const full = Object.assign(new FullStorage(), { getItem: (k: string) => s.getItem(k) });
  expect(saveDraft(full, 'u1', 'e1', kept({ ...values, title: 'Newer' }), now + 1000)).toBe(false);
  expect(readDraft(full, 'u1', 'e1', now + 1000)?.values.title).toBe('Newer');
  expect(readDraft(s, 'u1', 'e1', now + 1000)?.values.title).toBe('Newer');
});

test('blocked storage does not throw while pruning or clearing', () => {
  const blocked = new BlockedStorage();
  expect(() => pruneDrafts(blocked, u1, now)).not.toThrow();
  expect(() => clearAllDrafts(blocked)).not.toThrow();
});

test('sign-out removes every kept draft, memory and storage', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept(edited), now);
  saveDraft(s, 'u2', 'e2', kept(edited), now);
  s.setItem('sill.editor.panel', 'open');
  clearAllDrafts(s);
  expect(readDraft(s, 'u1', 'e1', now)).toBeNull();
  expect(readDraft(null, 'u2', 'e2', now)).toBeNull();
  expect(s.getItem('sill.editor.panel')).toBe('open');
});

test('a draft saved without storage is readable in this tab and writes nothing to the browser', () => {
  const s = storage();
  expect(saveDraft(null, 'u1', 'e1', kept(edited), now)).toBe(false);
  expect(s.length).toBe(0);
  expect(readDraft(s, 'u1', 'e1', now)?.values.title).toBe('My title');
});

test('a draft made at the revision still saved has no conflicts', () => {
  const plan = planRestore(values, draftOf({ baseVersion: 4 }), 4);
  expect(plan?.conflicts).toEqual([]);
  expect(plan?.keepNewer).toEqual({ title: 'My title' });
});

test('a stored draft with a missing or wrong field is not offered, and pruning drops it', () => {
  const s = storage();
  const good = { savedAt: now, base: values, values: edited };
  const { slug: _slug, ...noSlug } = edited;
  const bad: unknown[] = [
    { ...good, values: noSlug },
    { ...good, base: { ...values, seo: {} } },
    { ...good, values: { ...edited, body: ['text'] } },
    { ...good, comments: {} },
  ];
  for (const draft of bad) {
    s.setItem('sill.draft.u1.e1', JSON.stringify(draft));
    expect(readDraft(s, 'u1', 'e1', now)).toBeNull();
    pruneDrafts(s, u1, now);
    expect(s.length).toBe(0);
  }
  // Rules the form checks at save do not apply: an emptied title is still an edit.
  s.setItem('sill.draft.u1.e1', JSON.stringify({ ...good, values: { ...edited, title: '' } }));
  expect(readDraft(s, 'u1', 'e1', now)?.values.title).toBe('');
});

test('a translation status is a change only when it differs, an emptied one included', () => {
  const done: EntryFormValues = { ...values, translation_status: 'done' };
  expect(draftDiff(done, done)).toEqual([]);
  expect(draftDiff(done, values)).toEqual(['Translation status changed']);
  expect(changedFields(done, done)).toEqual([]);
  expect(changedFields(values, done)).toEqual(['translation_status']);
});

test("viewing as another user keeps the administrator's own drafts", () => {
  const s = storage();
  saveDraft(s, 'admin', 'e1', kept(edited), now);
  const impersonation: NonNullable<Profile['impersonation']> = {
    id: 'i1',
    administrator_id: 'admin',
    administrator_name: 'Admin',
    target_id: 'u1',
    target_name: 'Erin',
    reason: 'help',
    started_at: '2026-12-20T10:00:00Z',
    expires_at: '2026-12-20T10:30:00Z',
    ended_at: null,
    end_cause: '',
    active: true,
  };
  pruneDrafts(s, { id: 'u1', impersonation }, now);
  expect(readDraft(s, 'admin', 'e1', now)?.values.title).toBe('My title');
});
