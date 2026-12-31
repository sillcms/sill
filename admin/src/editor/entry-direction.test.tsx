/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from '../api';
import { contentModelQuery } from '../content-model';
import type { Entry } from '../entries';
import { siteQuery } from '../nav';
import { preferencesQuery } from '../preferences';
import type { PTObject } from '../pt/convert';
import { SlotContext } from '../shell/Shell';
import { profileFor } from '../test-capabilities';
import { EVENT_MODEL } from '../test-content-model';
import { EntryEditor } from './EntryEditor';

// A right-to-left entry is typed in its own direction, in the real entry
// editor, in happy-dom. The admin around the fields stays as it is.

const realFetch = globalThis.fetch;
const block = (style: string, value: string): PTObject => ({ _type: 'block', _key: `k-${value}`, style, markDefs: [], children: [{ _type: 'span', _key: `s-${value}`, text: value, marks: [] }] });
const entry: Entry = {
  id: 'e1',
  type: 'event',
  slug: 'shalom',
  lang: 'he',
  translation_group: 'g1',
  status: 'draft',
  title: 'שלום',
  body: [
    block('h2', 'כותרת'),
    { _type: 'sectionHero', _key: 'hero', heading: 'ברוכים', buttons: [{ text: 'עוד', href: '/more' }], settings: { anchorId: 'hero' } },
    { _type: 'sectionColumns', _key: 'cols', columns: [{ blocks: [] }, { blocks: [] }], settings: { anchorId: 'cols' } },
    { _type: 'sectionCta', _key: 'cta', heading: 'סוף', collapsed: true, settings: { anchorId: 'cta' } },
  ],
  seo: {},
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
};

let unmount = async () => {};
afterEach(async () => {
  await unmount();
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});
const wait = (ms: number) => act(async () => new Promise((resolve) => setTimeout(resolve, ms)));

async function mount(lang: string, openSeo = false) {
  localStorage.clear();
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0]) => (String(input).includes('live-preview') ? Response.json({ detail: 'no preview' }, { status: 404 }) : Response.json({ data: [], total: 0 })),
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor('editor'));
  client.setQueryData(preferencesQuery.queryKey, {});
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(siteQuery.queryKey, {
    name: 'Site',
    site_url: 'http://site.test',
    timezone: 'UTC',
    effective_render_mode: 'live',
    automatic_publishing: true,
    languages: [
      { code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true },
      { code: 'he', name: 'Hebrew', direction: 'rtl', url_prefix: 'he', is_default: false },
    ],
  });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <EntryEditor entry={{ ...entry, lang }} openSeo={openSeo} onReload={() => {}} /> });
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
  await wait(60);
  unmount = () => act(async () => mounted.unmount());
}

function q<T extends HTMLElement = HTMLElement>(sel: string): T {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
}
const attrs = (el: HTMLElement) => [el.getAttribute('lang'), el.getAttribute('dir')];
const HE = ['he', 'rtl'];

test("the title, the body, section fields and text custom fields take the entry language's tag and direction", async () => {
  await mount('he');
  expect(attrs(q('#title'))).toEqual(HE);
  expect(attrs(q('.ed .pt-editor:not(.sec-blocks-editor)'))).toEqual(HE);
  expect(attrs(q('[data-field="heading"]'))).toEqual(HE);
  expect(attrs(q('[data-field="buttons.0.text"]'))).toEqual(HE);
  expect(attrs(q('.sec-blocks-editor'))).toEqual(HE);
  expect(attrs(q('#field-venue'))).toEqual(HE);
  expect(attrs(q('.outline-text'))).toEqual(HE);
  expect(attrs(q('.sec-summary'))).toEqual(HE);
});

test('addresses, the slug and the admin around the fields stay left to right', async () => {
  await mount('he');
  expect(q('#slug').getAttribute('dir')).toBe('ltr');
  const link = [...document.querySelectorAll<HTMLInputElement>('.sec-card input')].find((i) => i.value === '/more');
  expect(link?.getAttribute('dir')).toBe('ltr');
  expect(q('.sec-card').getAttribute('dir')).toBe('ltr');
  expect(q('.sec-card').getAttribute('lang')).toBe('en');
  expect(q('.sec-bar').getAttribute('dir')).toBe('rtl');
  expect(q('.ed').getAttribute('dir')).toBeNull();
  expect(q('.ed .toolbar').getAttribute('dir')).toBeNull();
});

test("the SEO title and description take the entry's direction, the addresses beside them do not", async () => {
  await mount('he', true);
  expect(attrs(q('#seo-title-input'))).toEqual(HE);
  expect(attrs(q('#seo-description'))).toEqual(HE);
  expect(q('#seo-canonical').closest('[dir="rtl"]')).toBeNull();
  expect(q('#seo-og_image').closest('[dir="rtl"]')).toBeNull();
});

test("the columns of a Columns section run in the entry's direction, their labels in the admin's", async () => {
  await mount('he');
  expect(q('.sec-columns').getAttribute('dir')).toBe('rtl');
  for (const column of document.querySelectorAll<HTMLElement>('.sec-columns > *')) expect(attrs(column)).toEqual(['en', 'ltr']);
});

test('a lifted section moves down with the left arrow when the entry reads right to left', async () => {
  await mount('he');
  const handle = q<HTMLButtonElement>('.sec-handle');
  const press = (key: string) => act(async () => handle.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true })));
  const said = () => q('[aria-live="assertive"]').textContent;
  await press(' ');
  await press('ArrowLeft');
  expect(said()).toContain('position 2 of 3');
  await press('ArrowRight');
  expect(said()).toContain('position 1 of 3');
});

test('a left-to-right entry keeps left to right', async () => {
  await mount('en');
  expect(attrs(q('#title'))).toEqual(['en', 'ltr']);
  expect(attrs(q('[data-field="heading"]'))).toEqual(['en', 'ltr']);
  expect(q('.sec-bar').getAttribute('dir')).toBe('ltr');
});
