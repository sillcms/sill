/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { Editor } from '@tiptap/core';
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

// The outline, the focus keyword and the writing brief in the real entry
// editor, in happy-dom.

const realFetch = globalThis.fetch;
const realMatchMedia = window.matchMedia;

const text = (style: string, value: string): PTObject => ({ _type: 'block', _key: `k-${value}`, style, markDefs: [], children: [{ _type: 'span', _key: `s-${value}`, text: value, marks: [] }] });
const entry: Entry = {
  id: 'e1',
  type: 'post',
  slug: 'hello',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Hello',
  body: [
    text('normal', 'Lead'),
    text('h2', 'Body heading'),
    { _type: 'sectionHero', _key: 'hero', heading: 'Hero heading', settings: { anchorId: 'hero' } },
    { _type: 'sectionColumns', _key: 'cols', columns: [{ blocks: [] }, { blocks: [text('normal', 'Text'), text('h3', 'Column heading')] }], settings: { anchorId: 'cols' } },
    { _type: 'sectionCta', _key: 'cta', heading: 'Folded heading', collapsed: true, settings: { anchorId: 'cta' } },
  ],
  seo: {},
  focus_keyword: 'bread',
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
};

type Sent = Pick<Entry, 'focus_keyword'> & { translation_status?: string };
let saves: Sent[] = [];
let scrolled: Element[] = [];
let unmount = async () => {};

beforeEach(() => {
  saves = [];
  scrolled = [];
  localStorage.clear();
  Element.prototype.scrollIntoView = function scrollIntoView(this: Element) {
    scrolled.push(this);
  };
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (init?.method === 'PUT' && url.pathname.endsWith('/entries/e1')) {
        const sent: Sent = JSON.parse(String(init.body));
        saves.push(sent);
        return Response.json({ data: { ...entry, ...sent, version: 1 + saves.length } });
      }
      if (url.pathname.endsWith('/live-preview')) return Response.json({ detail: 'no preview' }, { status: 404 });
      return Response.json({ data: [], total: 0 });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(async () => {
  await unmount();
  globalThis.fetch = realFetch;
  window.matchMedia = realMatchMedia;
  document.body.innerHTML = '';
});

const wait = (ms: number) => act(async () => new Promise((resolve) => setTimeout(resolve, ms)));

function onPhone() {
  window.matchMedia = (query) => {
    const list = realMatchMedia.call(window, query);
    Object.defineProperty(list, 'matches', { value: query.includes('max-width: 767px') });
    return list;
  };
}

async function mount(shown: Entry = entry, role: Parameters<typeof profileFor>[0] = 'editor', openSeo = false, writing_brief?: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor(role));
  client.setQueryData(preferencesQuery.queryKey, {});
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(siteQuery.queryKey, { ...(writing_brief !== undefined && { writing_brief }), name: 'Site', site_url: 'http://site.test', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }] });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <EntryEditor entry={shown} openSeo={openSeo} onReload={() => {}} /> });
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

function q<T extends HTMLElement>(sel: string): T {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
}

async function choose(heading: string) {
  const button = [...document.querySelectorAll<HTMLButtonElement>('.outline-button')].find((b) => b.textContent?.includes(heading));
  if (!button) throw new Error(`no ${heading} in the outline`);
  button.focus();
  await act(async () => button.click());
  await wait(20);
}

// The text of the block the cursor is in, when the focus is in a text editor.
function cursorIn(): string | undefined {
  const dom = document.activeElement;
  const editor = dom && 'editor' in dom ? dom.editor : null;
  return editor instanceof Editor ? editor.state.selection.$from.parent.textContent : undefined;
}

test('an outline entry moves the cursor to its heading, in the text, a section field or a column', async () => {
  await mount();
  await choose('Body heading');
  expect(cursorIn()).toBe('Body heading');
  expect(scrolled.at(-1)?.textContent).toBe('Body heading');
  await choose('Hero heading');
  expect(document.activeElement instanceof HTMLInputElement && document.activeElement.value).toBe('Hero heading');
  expect(scrolled.at(-1) === document.activeElement).toBe(true);
  await choose('Column heading');
  expect(cursorIn()).toBe('Column heading');
  expect(scrolled.at(-1)?.textContent).toBe('Column heading');
});

test('a heading of a folded section moves the focus to its card', async () => {
  await mount();
  await choose('Folded heading');
  expect(document.activeElement?.closest('.sec-host')?.textContent).toContain('Folded heading');
});

test('on a phone an outline entry closes the sheet and leaves the focus in the heading', async () => {
  onPhone();
  await mount(entry, 'editor', true);
  expect(q('.ed-side').dataset.sheet).toBe('true');
  await choose('Column heading');
  expect(q('.ed-side').dataset.sheet).toBeUndefined();
  expect(cursorIn()).toBe('Column heading');
});

const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
async function typeKeyword(value: string) {
  const input = q<HTMLInputElement>('#focus-keyword');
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

test('the focus keyword loads with the entry and is saved with it', async () => {
  await mount();
  expect(q<HTMLInputElement>('#focus-keyword').value).toBe('bread');
  await typeKeyword('sourdough bread');
  await save();
  expect(saves.map((s) => s.focus_keyword)).toEqual(['sourdough bread']);
});

test('a focus keyword over the limit is refused in the form with a message', async () => {
  await mount();
  await typeKeyword('a'.repeat(101));
  await save();
  expect(saves).toEqual([]);
  expect(q('#focus-keyword-error').textContent).toBe('Focus keywords are at most 100 characters.');
});

test('who may not change the entry reads its focus keyword and cannot type in it', async () => {
  await mount({ ...entry, author_id: 'u2' }, 'contributor');
  const input = q<HTMLInputElement>('#focus-keyword');
  expect([input.value, input.readOnly]).toEqual(['bread', true]);
});

test('the writing brief shows folded above the title to who can edit the entry', async () => {
  await mount(entry, 'editor', false, 'Say we.\nNo jargon.');
  const brief = q<HTMLDetailsElement>('.ed-brief');
  expect(brief.open).toBe(false);
  expect(brief.querySelector('summary')?.textContent).toBe('Writing brief');
  expect(brief.querySelector('p')?.textContent).toBe('Say we.\nNo jargon.');
  expect(brief.compareDocumentPosition(q('#title')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
});

test('there is no writing brief when it is empty, or for who cannot edit the entry', async () => {
  await mount();
  expect(document.querySelector('.ed-brief')).toBeNull();
  await unmount();
  await mount({ ...entry, author_id: 'u2' }, 'contributor', false, 'Say we.');
  expect(document.querySelector('.ed-brief')).toBeNull();
});
