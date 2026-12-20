/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, test } from 'bun:test';
import { act, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { useForm } from 'react-hook-form';
import type { Entry } from '../entries';
import { clearAllDrafts, saveDraft } from './draft-store';
import { type EntryFormValues, formValues } from './form';
import { applyRestore, RestoreDraftNotice } from './KeptDraft';

const entry: Entry = {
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
  excerpt: '',
};
const block = (key: string) => ({ _type: 'block', _key: key, style: 'normal', markDefs: [], children: [] });

const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  clearAllDrafts(localStorage);
});

async function mount() {
  // Kept at version 1: only the title changed.
  const base = formValues(entry);
  saveDraft(localStorage, 'u1', 'e1', { base, baseVersion: 1, values: { ...base, title: 'My title' } });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  let setEntry: (e: Entry) => void = () => {};
  let values: () => EntryFormValues = () => base;
  let edit: (slug: string) => void = () => {};
  function Harness() {
    const [current, set] = useState(entry);
    setEntry = set;
    const form = useForm<EntryFormValues>({ defaultValues: formValues(entry) });
    values = form.getValues;
    edit = (slug) => form.setValue('slug', slug, { shouldDirty: true });
    return <RestoreDraftNotice userId="u1" entry={current} onRestore={(changes) => applyRestore(form, changes)} />;
  }
  await act(async () => root.render(<Harness />));
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  const button = (name: string) => [...host.querySelectorAll('button')].find((b) => b.textContent === name);
  return { host, button, values, setEntry: (e: Entry) => act(async () => setEntry(e)), edit: (s: string) => act(async () => edit(s)) };
}

test('a restore keeps what changed while the notice was open: a newer saved body and the editor\'s own edits', async () => {
  const m = await mount();
  // Someone saves a new body, and the editor types a slug, before Restore.
  await m.setEntry({ ...entry, version: 2, body: [block('n')] });
  await m.edit('my-slug');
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
