/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, setSystemTime, test } from 'bun:test';
import { act, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { useForm } from 'react-hook-form';
import type { Profile } from '../api';
import type { Entry } from '../entries';
import { EVENT_FIELDS } from '../test-content-model';
import { type CommentDrafts, commentDrafts } from './comment-drafts';
import { clearAllDrafts, DRAFT_TTL_MS, type DraftInput, draftKey, readDrafts, removeDraft, saveDraft } from './draft-store';
import { fieldValues } from './custom-fields';
import { type EntryFormValues, formValues } from './form';
import { sessionState } from '../session-expiry';
import { applyRestore, RestoreDraftNotice, savedForm, useKeepDraftOnSessionEnd } from './KeptDraft';

const saved: Entry = {
  id: 'e1',
  type: 'post',
  slug: 'winter-menu',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Winter menu',
  body: [],
  seo: {},
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
};
const entry = saved;
const customFields = EVENT_FIELDS;
const block = (key: string) => ({ _type: 'block', _key: key, style: 'normal', markDefs: [], children: [] });

const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  clearAllDrafts(localStorage);
  sessionState.signedIn();
  commentDrafts.clearAll();
  setSystemTime();
});

async function mount(extra: Partial<DraftInput> = {}, savedAt = Date.now(), entry = saved) {
  // Kept at version 1: only the title changed.
  const base = savedForm(saved, customFields);
  saveDraft(localStorage, 'u1', 'e1', 'p1-1', { base, baseVersion: 1, values: { ...base, title: 'My title' }, ...extra }, savedAt);
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  let setEntry: (e: Entry) => void = () => {};
  let values: () => EntryFormValues = () => base;
  let edit: (change: { title?: string; slug?: string; venue?: string }) => void = () => {};
  let comments: CommentDrafts | null = null;
  function Harness() {
    const [current, set] = useState(entry);
    setEntry = set;
    const form = useForm<EntryFormValues>({ defaultValues: { ...formValues(entry), fields: fieldValues(customFields, entry.fields) } });
    values = form.getValues;
    edit = (change) => {
      if (change.title !== undefined) form.setValue('title', change.title, { shouldDirty: true });
      if (change.slug !== undefined) form.setValue('slug', change.slug, { shouldDirty: true });
      if (change.venue !== undefined) form.setValue('fields.venue', change.venue, { shouldDirty: true });
    };
    return (
      <RestoreDraftNotice
        userId="u1"
        entry={current}
        customFields={customFields}
        form={form}
        onRestore={(changes, restored) => {
          applyRestore(form, changes);
          comments = restored;
        }}
      />
    );
  }
  await act(async () => root.render(<Harness />));
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  const button = (name: string) => [...host.querySelectorAll('button')].find((b) => b.textContent === name);
  return { host, button, values, setEntry: (e: Entry) => act(async () => setEntry(e)), edit: (c: Parameters<typeof edit>[0]) => act(async () => edit(c)), comments: () => comments };
}


test('viewing as another user keeps no copy of an unsaved draft', async () => {
  const impersonation: NonNullable<Profile['impersonation']> = {
    id: 'imp1',
    administrator_id: 'a1',
    administrator_name: 'Admin',
    target_id: 'u1',
    target_name: 'Editor',
    reason: 'check',
    started_at: '2026-12-20T10:00:00Z',
    expires_at: '2026-12-20T10:30:00Z',
    ended_at: null,
    end_cause: '',
    active: true,
  };
  const base = savedForm(saved, customFields);
  function Harness() {
    useKeepDraftOnSessionEnd(
      { id: 'u1', impersonation },
      'e1',
      () => ({ base, baseVersion: 1, values: { ...base, title: 'Unsaved' } }),
      () => {},
    );
    return null;
  }
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  await act(async () => root.render(<Harness />));
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  await act(async () => sessionState.end());
  const keys = Array.from({ length: localStorage.length }, (_, i) => localStorage.key(i));
  expect(keys.some((key) => key?.startsWith('sill.draft.'))).toBe(false);
});

test('a restore keeps what changed while the notice was open: a newer saved body and the editor\'s own edits', async () => {
  const m = await mount();
  // Someone saves a new body, and the editor types a slug, before Restore.
  await m.setEntry({ ...entry, version: 2, body: [block('n')] });
  await m.edit({ slug: 'my-slug' });
  await act(async () => m.button('Restore')?.click());
  expect(m.values().title).toBe('My title');
  expect(m.values().slug).toBe('my-slug');
  // The form's body is the editor's, untouched by a restore that did not change it.
  expect(m.values().body).toEqual([]);
});

test('a newer saved title arriving while the notice is open becomes a conflict at restore', async () => {
  const m = await mount();
  expect(m.host.querySelector('[role="alert"]')).toBeNull();
  await m.setEntry({ ...entry, version: 2, title: 'Their title' });
  expect(m.host.querySelector('[role="alert"]')?.textContent).toContain('Title');
  await act(async () => m.button('Restore, keep the newer Title')?.click());
  // Keeping the newer title restores nothing over it.
  expect(m.values().title).toBe('Winter menu');
});

const press = (m: Awaited<ReturnType<typeof mount>>, name: string) =>
  act(async () => {
    const b = m.button(name);
    if (!b) throw new Error(`no ${name} in ${m.host.textContent}`);
    b.click();
  });

test('Restore asks before replacing a title typed while the notice was open, and keeps it when declined', async () => {
  const m = await mount({ values: { ...savedForm(entry, customFields), title: 'My title', slug: 'my-slug' } });
  await m.edit({ title: 'Typed since' });
  await press(m, 'Restore');
  expect(m.values().title).toBe('Typed since');
  expect(m.host.querySelector('[role="alert"]')?.textContent).toContain('newer changes to Title');
  await press(m, 'Restore, keep the newer Title');
  expect(m.values()).toMatchObject({ title: 'Typed since', slug: 'my-slug' });
  expect(m.host.textContent).toBe('');
});

test('a title typed while the notice was open is replaced once that is chosen', async () => {
  const m = await mount();
  await m.edit({ title: 'Typed since' });
  await press(m, 'Restore');
  await press(m, 'Restore and replace the newer');
  expect(m.values().title).toBe('My title');
});

test('a field typed after the question is asked about too', async () => {
  const m = await mount({ values: { ...savedForm(entry, customFields), title: 'My title', slug: 'my-slug' } });
  await m.edit({ title: 'Typed since' });
  await press(m, 'Restore');
  await m.edit({ slug: 'typed-slug' });
  await press(m, 'Restore and replace the newer');
  expect(m.values()).toMatchObject({ title: 'Typed since', slug: 'typed-slug' });
  await press(m, 'Restore, keep the newer Title, Slug');
  expect(m.values()).toMatchObject({ title: 'Typed since', slug: 'typed-slug' });
});

test('a translation status picked and saved while the notice was open is asked about', async () => {
  const m = await mount({ values: { ...savedForm(entry, customFields), translation_status: 'in_progress' } });
  // The save stores the status and empties the field.
  await m.setEntry({ ...entry, version: 2, translation_status: 'needs_review' });
  expect(m.host.querySelector('[role="alert"]')?.textContent).toContain('Translation status');
  await press(m, 'Restore, keep the newer Translation status');
  expect(m.values().translation_status).toBe('');
});

test('a reply typed while the notice was open is kept, with the other kept replies restored', async () => {
  const m = await mount({ values: savedForm(entry, customFields), comments: { replies: { t1: 'Kept one', t2: 'Kept two' } } });
  commentDrafts.setReply('e1', 't1', 'Typed since');
  await press(m, 'Restore');
  expect(m.comments()).toBeNull();
  await press(m, 'Restore, keep the newer Comment text');
  expect(m.comments()).toEqual({ replies: { t1: 'Typed since', t2: 'Kept two' } });
});

test('kept comment text alone is handed back', async () => {
  const m = await mount({ values: savedForm(entry, customFields), comments: { replies: { t1: 'Kept one' } } });
  await press(m, 'Restore');
  expect(m.comments()).toEqual({ replies: { t1: 'Kept one' } });
});

test('a copy discarded in another tab restores nothing here', async () => {
  const m = await mount();
  removeDraft(localStorage, draftKey('u1', 'e1', 'p1-1'));
  await press(m, 'Restore');
  expect(m.values().title).toBe('Winter menu');
  expect(m.host.textContent).toBe('');
});

test('Restore pressed after the draft passed its day restores nothing', async () => {
  const m = await mount();
  setSystemTime(Date.now() + DRAFT_TTL_MS + 1000);
  await press(m, 'Restore');
  expect(m.values().title).toBe('Winter menu');
  expect(m.host.textContent).toBe('');
});

test('an open notice goes away when its draft passes a day', async () => {
  const m = await mount({}, Date.now() - DRAFT_TTL_MS + 150);
  expect(m.button('Restore')).toBeDefined();
  await act(async () => new Promise((resolve) => setTimeout(resolve, 250)));
  expect(m.host.textContent).toBe('');
  expect(readDrafts(localStorage, 'u1', 'e1')).toEqual([]);
});

test('a translation status someone saved before the editor opened again is asked about', async () => {
  // Kept at version 1 with the status done; someone has set needs_review since.
  const m = await mount({ values: { ...savedForm(entry, customFields), translation_status: 'in_progress' } }, Date.now(), { ...entry, version: 2, translation_status: 'needs_review' });
  expect(m.host.querySelector('[role="alert"]')?.textContent).toContain('Translation status');
  await press(m, 'Restore, keep the newer Translation status');
  expect(m.values().translation_status).toBe('');
});

test('the copy of another tab is offered after the own one, and does not replace it unasked', async () => {
  const base = savedForm(entry, customFields);
  saveDraft(localStorage, 'u1', 'e1', 'p2-1', { base, baseVersion: 1, values: { ...base, title: 'Other tab', slug: 'other-slug' } });
  const m = await mount();
  expect(m.host.textContent).toContain('“My title”');
  await press(m, 'Restore');
  expect(m.values().title).toBe('My title');
  expect(m.host.textContent).toContain('in another tab');
  expect(m.host.querySelector('[role="alert"]')?.textContent).toContain('newer changes to Title');
  await press(m, 'Restore, keep the newer Title');
  expect(m.values()).toMatchObject({ title: 'My title', slug: 'other-slug' });
  expect(m.host.textContent).toBe('');
  expect(readDrafts(localStorage, 'u1', 'e1')).toEqual([]);
});

test('a custom field comes back on its own, and the newer value of another stays', async () => {
  const event: Entry = { ...entry, type: 'event', fields: { venue: 'Hall', directions: 'Door A' } };
  const base = savedForm(event, customFields);
  // Kept at version 1; someone has saved other directions since.
  const newer: Entry = { ...event, version: 2, fields: { venue: 'Hall', directions: 'Door B' } };
  const m = await mount({ base, values: { ...base, fields: { ...base.fields, venue: 'Barn' } } }, Date.now(), newer);
  expect([...m.host.querySelectorAll('li')].map((li) => li.textContent)).toEqual(['Venue changed']);
  expect(m.host.querySelector('[role="alert"]')).toBeNull();
  await press(m, 'Restore');
  expect(m.values().fields).toMatchObject({ venue: 'Barn', directions: 'Door B' });
});

test('a custom field saved or typed since is named and kept when the newer one is chosen', async () => {
  const event: Entry = { ...entry, type: 'event', fields: { venue: 'Hall', directions: 'Door A' } };
  const base = savedForm(event, customFields);
  const kept = { ...base, title: 'My title', fields: { ...base.fields, venue: 'Barn', directions: 'Door C' } };
  const newer: Entry = { ...event, version: 2, fields: { venue: 'Hall', directions: 'Door B' } };
  const m = await mount({ base, values: kept }, Date.now(), newer);
  expect(m.host.querySelector('[role="alert"]')?.textContent).toContain('newer changes to Directions.');
  await m.edit({ venue: 'Typed since' });
  await press(m, 'Restore and replace the newer');
  expect(m.values().fields).toMatchObject({ venue: 'Typed since', directions: 'Door B' });
  await press(m, 'Restore, keep the newer Directions, Venue');
  expect(m.values().title).toBe('My title');
  expect(m.values().fields).toMatchObject({ venue: 'Typed since', directions: 'Door B' });
});
