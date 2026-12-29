/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { changedFields, clearAllDrafts, DRAFT_TTL_MS, type DraftInput, draftDiff, draftKey, planRestore, pruneDrafts, pruneExpiredDrafts, readDrafts, removeDraft, saveDraft as saveCopy } from './draft-store';
import { BlockedStorage, FullStorage } from '../storage-fakes';
import type { Profile } from '../api';
import type { EntryFormValues } from './form';
import { field } from '../test-content-model';

const values: EntryFormValues = {
  title: 'Saved title',
  slug: 'saved-title',
  body: [],
  seo: { title: '', description: '', canonical: '', robots: '', og_image: '', ai_usage: { search: 'follow', ai_input: 'follow', ai_train: 'follow' } },
  translation_status: '',
  cover_media_id: null,
  comments_closed: false,
  excerpt: '',
  focus_keyword: '',
  fields: {},
};
const u1 = { id: 'u1', impersonation: null };
const now = Date.parse('2026-12-20T10:00:00Z');

const saveDraft = (s: Storage | null, user: string, entry: string, draft: DraftInput, at: number, copy = 'p1-1') => saveCopy(s, user, entry, copy, draft, at);
const readDraft = (s: Storage | null, user: string, entry: string, at: number) => readDrafts(s, user, entry, at)[0]?.draft ?? null;
const kept = (v: EntryFormValues = values, base: EntryFormValues = values): DraftInput => ({ base, values: v });

function storage(): Storage {
  sessionStorage.clear();
  localStorage.clear();
  return localStorage;
}

test('a kept draft is read back for the same user and entry only', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept({ ...values, title: 'Unsaved title' }), now);
  expect(readDraft(s, 'u1', 'e1', now)?.values.title).toBe('Unsaved title');
  expect(readDraft(s, 'u2', 'e1', now)).toBeNull();
  expect(readDraft(s, 'u1', 'e2', now)).toBeNull();
  removeDraft(s, draftKey('u1', 'e1', 'p1-1'));
  expect(readDraft(s, 'u1', 'e1', now)).toBeNull();
});

test('a draft older than a day is dropped', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept(), now);
  expect(readDraft(s, 'u1', 'e1', now + DRAFT_TTL_MS + 1)).toBeNull();
  pruneDrafts(s, u1, now + DRAFT_TTL_MS + 1);
  expect(s.length).toBe(0);
});

test('the sign-in page cleanup drops expired drafts for every user and keeps the rest', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept(), now);
  saveDraft(s, 'u2', 'e1', kept(), now, 'p2-1');
  saveDraft(s, 'u2', 'e2', kept(), now - DRAFT_TTL_MS - 1, 'p2-1');
  pruneExpiredDrafts(s, now);
  expect(readDraft(s, 'u1', 'e1', now)).not.toBeNull();
  expect(readDraft(s, 'u2', 'e1', now)).not.toBeNull();
  expect(s.getItem(draftKey('u2', 'e2', 'p2-1'))).toBeNull();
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
  expect(draftDiff(values, values, [])).toEqual([]);
  expect(draftDiff(values, { ...values, title: 'New title', body: [{ _type: 'block' }], cover_media_id: 'm1' }, [])).toEqual([
    'Title: “Saved title” → “New title”',
    'Body text changed',
    'Cover image changed',
  ]);
});

const edited = { ...values, title: 'My title' };
const draftOf = (extra: Partial<DraftInput> = {}) => ({ savedAt: now, ...kept(edited), ...extra });

test('a restore lays only the editor\'s changed fields over the entry as saved now', () => {
  const newer = { ...values, body: [{ _type: 'block', _key: 'n' }] };
  const plan = planRestore(newer, draftOf(), []);
  expect(plan?.conflicts).toEqual([]);
  expect(plan?.replaceNewer).toEqual({ title: 'My title' });
  expect(plan?.lines).toEqual(['Title: “Saved title” → “My title”']);
});

test('a field someone else saved after the editor opened is a conflict, kept unless the user replaces it', () => {
  const newer = { ...values, title: 'Their title', body: [{ _type: 'block', _key: 'n' }] };
  const plan = planRestore(newer, draftOf(), []);
  expect(plan?.conflicts).toEqual(['Title']);
  // The body was not the editor's change: neither choice touches it.
  expect(plan?.keepNewer).toEqual({});
  expect(plan?.replaceNewer).toEqual({ title: 'My title' });
});

test('comment text alone is worth restoring, and an unchanged draft is not', () => {
  expect(planRestore(values, { savedAt: now, ...kept() }, [])).toBeNull();
  const comments = { replies: { t1: 'A reply' } };
  expect(planRestore(values, { savedAt: now, ...kept(), comments }, [])?.lines).toEqual(['Comment text']);
});

test('two tabs on one entry keep a copy each, and a tab reads its own first', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept({ ...values, title: 'Tab one' }), now, 'one-1');
  const tabOne = sessionStorage.getItem('sill.draft-tab');
  saveDraft(s, 'u1', 'e1', kept({ ...values, title: 'Tab two' }), now + 1000, 'two-1');
  const titles = () => readDrafts(s, 'u1', 'e1', now + 2000).map((c) => [c.draft.values.title, c.own]);
  expect(titles()).toEqual([['Tab two', true], ['Tab one', false]]);
  sessionStorage.setItem('sill.draft-tab', tabOne ?? '');
  expect(titles()).toEqual([['Tab one', true], ['Tab two', false]]);
});

test('blocked storage does not throw while pruning or clearing', () => {
  const blocked = new BlockedStorage();
  expect(() => pruneDrafts(blocked, u1, now)).not.toThrow();
  expect(() => clearAllDrafts(blocked)).not.toThrow();
  expect(() => saveDraft(new FullStorage(), 'u1', 'e1', kept(edited), now)).not.toThrow();
  expect(readDrafts(blocked, 'u1', 'e1', now)).toEqual([]);
});

test('sign-out removes every kept draft', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept(edited), now);
  saveDraft(s, 'u2', 'e2', kept(edited), now);
  s.setItem('sill.editor.panel', 'open');
  clearAllDrafts(s);
  expect(readDraft(s, 'u1', 'e1', now)).toBeNull();
  expect(readDraft(s, 'u2', 'e2', now)).toBeNull();
  expect(s.getItem('sill.editor.panel')).toBe('open');
});

test('a draft made at the revision still saved has no conflicts', () => {
  const plan = planRestore(values, draftOf({ baseVersion: 4 }), [], 4);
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
    { ...good, values: { ...edited, body: [{ _type: 'block', children: 'invalid' }] } },
    { ...good, values: { ...edited, body: [{ _type: 'block', children: [{ _type: 'span' }] }] } },
    { ...good, values: { ...edited, body: [{ _type: 'block', children: [{ _type: 'span', text: 'Hello', marks: 42 }] }] } },
    { ...good, values: { ...edited, body: [{ _type: 'block', markDefs: [null] }] } },
    { ...good, comments: {} },
  ];
  for (const draft of bad) {
    s.setItem(draftKey('u1', 'e1', 'p1-1'), JSON.stringify(draft));
    expect(readDraft(s, 'u1', 'e1', now)).toBeNull();
    pruneDrafts(s, u1, now);
    expect(s.length).toBe(0);
  }
  // Blocks the editor writes or keeps as they are pass.
  const body = [
    { _type: 'block', markDefs: [{ _type: 'link', _key: 'l', href: '/' }], children: [{ _type: 'span', text: 'a', marks: ['l'] }, { _type: 'global', key: 'phone' }] },
    { _type: 'sectionHero', heading: 'Hello' },
  ];
  s.setItem(draftKey('u1', 'e1', 'p1-1'), JSON.stringify({ ...good, values: { ...edited, body } }));
  expect(readDraft(s, 'u1', 'e1', now)?.values.body).toEqual(body);
  // Rules the form checks at save do not apply: an emptied title is still an edit.
  s.setItem(draftKey('u1', 'e1', 'p1-1'), JSON.stringify({ ...good, values: { ...edited, title: '' } }));
  expect(readDraft(s, 'u1', 'e1', now)?.values.title).toBe('');
});

test('a translation status is a change only when it differs, an emptied one included', () => {
  const done: EntryFormValues = { ...values, translation_status: 'done' };
  expect(draftDiff(done, done, [])).toEqual([]);
  expect(draftDiff(done, values, [])).toEqual(['Translation status changed']);
  expect(changedFields(done, done, [])).toEqual([]);
  expect(changedFields(values, done, [])).toEqual(['translation_status']);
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

test('a custom field no longer shown is not offered, and one labelled like another shows its key', () => {
  const base = { ...values, fields: { cover: '', note: '' } };
  const draft = { savedAt: now, base, values: { ...base, cover_media_id: 'm1', fields: { cover: 'm2', note: 'Mine' } } };
  const plan = planRestore(base, draft, [field('cover', 'media', { label: 'Cover image' })]);
  expect(plan?.lines).toEqual(['Cover image changed', 'Cover image (cover) changed']);
  expect(plan?.replaceNewer).toEqual({ cover_media_id: 'm1', fields: { cover: 'm2' } });
});

test('a copy kept before the form had custom fields is still offered', () => {
  const s = storage();
  const { fields: _, ...before } = values;
  s.setItem(draftKey('u1', 'e1', 'p1-1'), JSON.stringify({ savedAt: now, base: before, values: { ...before, title: 'My title' } }));
  const draft = readDraft(s, 'u1', 'e1', now);
  expect(draft && planRestore(values, draft, [field('venue', 'text')])?.lines).toEqual(['Title: “Saved title” → “My title”']);
});

test('a kept focus keyword is offered, and a copy kept before the form had one leaves the stored one alone', () => {
  const s = storage();
  saveDraft(s, 'u1', 'e1', kept({ ...values, focus_keyword: 'bread' }), now);
  const draft = readDraft(s, 'u1', 'e1', now);
  if (!draft) throw new Error('no kept draft');
  expect(planRestore(values, draft, [])).toMatchObject({ lines: ['Focus keyword changed'], replaceNewer: { focus_keyword: 'bread' } });

  const { focus_keyword: _, ...before } = values;
  s.setItem(draftKey('u1', 'e2', 'p1-1'), JSON.stringify({ savedAt: now, base: before, values: { ...before, title: 'Mine' } }));
  const old = readDraft(s, 'u1', 'e2', now);
  if (!old) throw new Error('no kept draft');
  expect(planRestore({ ...values, focus_keyword: 'stored' }, old, [])?.replaceNewer).toEqual({ title: 'Mine' });
});
