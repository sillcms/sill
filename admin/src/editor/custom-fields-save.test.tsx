/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from '../api';
import { AUTOSAVE_DELAY } from '../autosave';
import { contentModelQuery, visibleFields } from '../content-model';
import type { Entry } from '../entries';
import { siteQuery } from '../nav';
import { preferencesQuery } from '../preferences';
import { SlotContext } from '../shell/Shell';
import { capabilitiesFor, profileFor } from '../test-capabilities';
import { EVENT_MODEL, EVENT_TYPE } from '../test-content-model';
import type { TranslationProgress } from '../translations';
import { sessionState } from '../session-expiry';
import { readDrafts } from './draft-store';
import { EntryEditor } from './EntryEditor';

// The real EntryEditor on an entry of a declared type, against an API that
// answers as the real one does for a required field and a stale version.

const realFetch = globalThis.fetch;

const event: Entry = {
  id: 'e1',
  type: 'event',
  slug: 'meetup',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Meetup',
  body: [],
  seo: {},
  fields: { venue: 'Hall', seats: 40 },
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
};
const english: TranslationProgress = { type: 'event', lang: 'en', name: 'English', entry_exists: true, entry_id: 'e1', status: 'draft', translation_status: 'done', source_changed: false };
const german: TranslationProgress = { ...english, lang: 'de', name: 'Deutsch', entry_id: 'e2' };

type Sent = { title: string; fields?: NonNullable<Entry['fields']> };
let server: Entry = event;
let saves: Sent[] = [];
// Set to hold every answer to a save until it is called.
let hold: Promise<void> | undefined;
let refuse: { field: string; message: string } | undefined;
let translationFailures = 0;
const refusal = (field: string, message: string) => Response.json({ status: 422, detail: message, errors: [{ field, message }] }, { status: 422 });

beforeEach(() => {
  server = event;
  saves = [];
  hold = undefined;
  refuse = undefined;
  translationFailures = 0;
  localStorage.clear();
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (init?.method === 'PUT' && /\/entries\/e\d$/.test(url.pathname)) {
        const sent: Sent = JSON.parse(String(init.body));
        saves.push(sent);
        await hold;
        if (new Headers(init.headers).get('If-Match') !== `"${server.version}"`) {
          return Response.json({ status: 409, code: 'stale_version', current_version: server.version }, { status: 409 });
        }
        if (refuse) return refusal(refuse.field, refuse.message);
        const fields = { ...server.fields, ...sent.fields };
        if (!fields.venue) return refusal('fields.venue', 'Venue is required');
        server = { ...server, title: sent.title, fields, version: (server.version ?? 0) + 1 };
        return Response.json({ data: server });
      }
      if (url.pathname.endsWith('/translations')) {
        if (translationFailures > 0) {
          translationFailures -= 1;
          return Response.json({ detail: 'translations unavailable' }, { status: 500 });
        }
        return Response.json({ data: [english, german] });
      }
      return Response.json({ data: [], total: 0 });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const wait = (ms: number) => act(async () => new Promise((resolve) => setTimeout(resolve, ms)));

async function mount(entry: Entry = server, role: Profile['role'] = 'editor') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor(role));
  client.setQueryData(preferencesQuery.queryKey, {});
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }, { code: 'de', name: 'Deutsch', direction: 'ltr', url_prefix: 'de', is_default: false }] });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <EntryEditor entry={entry} onReload={() => {}} /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
  await router.load();
  const mounted = createRoot(document.body.appendChild(document.createElement('div')));
  const slots = Object.fromEntries(['lead', 'crumb', 'status', 'action'].map((name) => [name, document.body.appendChild(document.createElement('div'))]));
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <SlotContext.Provider value={slots}>
          <RouterProvider router={router} />
        </SlotContext.Provider>
      </QueryClientProvider>,
    ),
  );
  await wait(40);
  return { unmount: () => act(async () => mounted.unmount()) };
}

function q<T extends HTMLElement>(sel: string): T {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
}
const row = (key: string) => q(`.ed-cf:has(#field-${key})`);
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
async function type(key: string, value: string) {
  const input = q<HTMLInputElement>(`#field-${key}`);
  await act(async () => {
    input.value = value;
    if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue(`not ${value}`);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
async function save() {
  await act(async () => window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true })));
  await wait(20);
}

test('a blank required field shows the server\'s message under it, and the fixed value is saved and loads again', async () => {
  const page = await mount();
  await type('venue', '');
  await save();
  expect(row('venue').querySelector('.ui-error')?.textContent).toBe('Venue is required');
  expect(document.activeElement).toBe(q('#field-venue'));
  expect(q('.ed-save-top').textContent).toContain('Unsaved changes');
  await type('venue', 'Barn');
  await save();
  expect(row('venue').querySelector('.ui-error')).toBeNull();
  expect(q('.ed-save-top').textContent).toContain('Saved to draft');
  expect(saves.map((s) => s.fields)).toEqual([{ venue: null }, { venue: 'Barn' }]);
  await page.unmount();

  const again = await mount(server);
  expect(q<HTMLInputElement>('#field-venue').value).toBe('Barn');
  expect(q<HTMLInputElement>('#field-seats').value).toBe('40');
  await again.unmount();
});

test('a value the manifest rules out is stopped before it is sent', async () => {
  const page = await mount();
  await type('seats', '501');
  await save();
  expect(row('seats').querySelector('.ui-error')?.textContent).toBe('Seats must be at most 500');
  expect(saves).toEqual([]);
  await page.unmount();
});

test('a refusal of a field this form does not show is said at the top', async () => {
  refuse = { field: 'fields.gone', message: 'Gone is not a field of type event' };
  const page = await mount();
  await type('venue', 'Barn');
  await save();
  expect(q('#entry-error').textContent).toBe('Gone is not a field of type event');
  await page.unmount();
});

test('autosave stores a changed field, and waits while a required one is empty', async () => {
  const page = await mount();
  await type('venue', '');
  await wait(AUTOSAVE_DELAY + 200);
  expect(saves).toEqual([]);
  await type('venue', 'Barn');
  await wait(AUTOSAVE_DELAY + 200);
  expect(saves.map((s) => s.fields)).toEqual([{ venue: 'Barn' }]);
  await page.unmount();
}, 10_000);

test('a field put back while its save ran is saved again', async () => {
  let release = () => {};
  hold = new Promise((resolve) => {
    release = resolve;
  });
  const page = await mount();
  await type('venue', 'Barn');
  await save();
  await type('venue', 'Hall');
  await save();
  release();
  await wait(40);
  expect(saves.map((s) => s.fields)).toEqual([{ venue: 'Barn' }, { venue: 'Hall' }]);
  expect(server.fields?.venue).toBe('Hall');
  await page.unmount();
});

test('a field changed elsewhere meanwhile is not overwritten', async () => {
  const page = await mount();
  server = { ...server, fields: { venue: 'Castle' }, version: 5 };
  await type('venue', 'Barn');
  await save();
  expect(document.body.textContent).toContain('Changed elsewhere');
  expect(server.fields?.venue).toBe('Castle');
  await page.unmount();
});

test('custom fields typed before the session ended are offered again and saved once restored', async () => {
  const page = await mount();
  await type('venue', '');
  await type('directions', 'Door C');
  await act(async () => sessionState.end());
  // The page is closed while signed out, and someone saves another field meanwhile.
  await page.unmount();
  const kept = readDrafts(localStorage, 'u1', 'e1')[0]?.draft;
  expect(kept?.values.fields).toEqual({ venue: '', directions: 'Door C' });
  expect(Object.keys(kept?.base.fields ?? {}).sort()).toEqual(['directions', 'venue']);
  await act(async () => sessionState.signedIn());
  expect(saves).toEqual([]);
  server = { ...server, fields: { ...server.fields, seats: 60 }, version: 5 };
  const again = await mount();
  expect([...document.querySelectorAll('.ed-kept li')].map((li) => li.textContent)).toEqual(['Venue changed', 'Directions changed']);
  await act(async () => [...document.querySelectorAll<HTMLButtonElement>('.ed-kept button')].find((b) => b.textContent === 'Restore')?.click());
  expect(q<HTMLInputElement>('#field-venue').value).toBe('');
  expect(q<HTMLTextAreaElement>('#field-directions').value).toBe('Door C');
  expect(q<HTMLInputElement>('#field-seats').value).toBe('60');
  await type('venue', 'Barn');
  await save();
  expect(saves.map((s) => s.fields)).toEqual([{ venue: 'Barn', directions: 'Door C' }]);
  await again.unmount();
});

test('a contributor sees the fields of an event someone else wrote and cannot change them', async () => {
  const page = await mount({ ...event, author_id: 'u2' }, 'contributor');
  expect(q<HTMLInputElement>('#field-venue').value).toBe('Hall');
  expect([...document.querySelectorAll<HTMLInputElement>('.ed-cfs input:not([aria-hidden])')].filter((el) => !el.matches(':disabled'))).toEqual([]);
  await save();
  expect(saves).toEqual([]);
  await page.unmount();
  const own = await mount({ ...event, author_id: 'u1' }, 'contributor');
  expect(q('#field-venue').matches(':disabled')).toBe(false);
  await own.unmount();
});

test('a field shared by all languages is changed on the default-language entry only', async () => {
  const stored = { venue: 'Halle', starts_on: '2027-01-31' };
  server = { ...event, id: 'e2', lang: 'de', fields: stored };
  const page = await mount();
  expect(q('#field-starts_on').matches(':disabled')).toBe(true);
  expect(row('starts_on').textContent).toContain('The same in every language. Change it on the English entry.');
  expect(row('starts_on').querySelector('a')?.getAttribute('href')).toBe('/entries/e1');
  expect(q('#field-venue').matches(':disabled')).toBe(false);
  await type('venue', 'Scheune');
  await save();
  expect(saves.map((s) => s.fields)).toEqual([{ venue: 'Scheune' }]);
  await page.unmount();

  server = { ...event, fields: stored };
  const source = await mount();
  expect(q('#field-starts_on').matches(':disabled')).toBe(false);
  await source.unmount();
});

test('shared fields stay read-only when their languages cannot load, and retry opens them when it can', async () => {
  translationFailures = 1;
  const page = await mount();
  expect(q('#field-starts_on').matches(':disabled')).toBe(true);
  expect(document.body.textContent).toContain('Could not check the other languages.');
  const retry = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent === 'Retry');
  expect(retry).toBeDefined();
  await act(async () => retry?.click());
  await wait(40);
  expect(q('#field-starts_on').matches(':disabled')).toBe(false);
  expect(document.body.textContent).not.toContain('Could not check the other languages.');
  await page.unmount();
});

test('an admin-only field shows to those who may read entries', async () => {
  const keys = (capabilities: string[]) => visibleFields(EVENT_TYPE, { capabilities }).map((f) => f.key);
  expect(keys(capabilitiesFor('contributor'))).toContain('budget_note');
  expect(keys(['entries:edit_own'])).not.toContain('budget_note');
});
