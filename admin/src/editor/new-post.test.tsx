/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from '../api';
import { AUTOSAVE_DELAY } from '../autosave';
import { contentModelQuery } from '../content-model';
import type { Entry } from '../entries';
import { siteQuery } from '../nav';
import { preferencesQuery } from '../preferences';
import { SlotContext } from '../shell/Shell';
import { profileFor } from '../test-capabilities';
import { BUILT_IN_MODEL } from '../test-content-model';
import { EntryEditor } from './EntryEditor';

// The real EntryEditor on a new post, against an API that answers as the real
// one does for a slug another entry has.

const realFetch = globalThis.fetch;

const post: Entry = {
  id: 'e1',
  type: 'post',
  slug: 'untitled-a1b2c3',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Untitled',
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

type Sent = { title: string; slug: string; excerpt: string };
let server: Entry = post;
let saves: Sent[] = [];
let taken: string[] = [];
// Set to hold every answer to a save until it resolves.
let hold: Promise<void> | undefined;

beforeEach(() => {
  server = post;
  saves = [];
  taken = [];
  hold = undefined;
  localStorage.clear();
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (init?.method === 'PUT' && url.pathname.endsWith('/entries/e1')) {
        const sent: Sent = JSON.parse(String(init.body));
        saves.push(sent);
        await hold;
        if (taken.includes(sent.slug)) return Response.json({ status: 409, code: 'conflict', detail: 'an entry with this type, language and slug already exists' }, { status: 409 });
        server = { ...server, title: sent.title, slug: sent.slug, excerpt: sent.excerpt, version: (server.version ?? 0) + 1 };
        return Response.json({ data: server });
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

async function mount(entry: Entry = server) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor('editor'));
  client.setQueryData(preferencesQuery.queryKey, {});
  client.setQueryData(contentModelQuery.queryKey, BUILT_IN_MODEL);
  client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }] });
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

// Types as a person does, through React's own value setter.
async function fill(selector: string, value: string) {
  const el = q<HTMLTextAreaElement>(selector);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set?.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

test('the address of a new post follows its title, and its excerpt is saved from the editor', async () => {
  const page = await mount();
  await fill('#title', 'September studio update');
  await fill('#excerpt', 'What we build this autumn.');
  expect(q<HTMLInputElement>('#slug').value).toBe('september-studio-update');
  await wait(AUTOSAVE_DELAY + 100);
  expect(saves.at(-1)).toMatchObject({ slug: 'september-studio-update', excerpt: 'What we build this autumn.' });
  await page.unmount();
});

test('a title another post has still saves, under an address with an ending', async () => {
  taken = ['monthly-meetup'];
  const page = await mount();
  await fill('#title', 'Monthly meetup');
  await wait(AUTOSAVE_DELAY + 100);
  expect(saves.map((s) => s.slug)).toEqual(['monthly-meetup', expect.stringMatching(/^monthly-meetup-([a-z][0-9]){3}$/)]);
  expect(server.title).toBe('Monthly meetup');
  expect(q<HTMLInputElement>('#slug').value).toBe(server.slug);
  await page.unmount();
});

test('an address somebody chose stays when the title changes', async () => {
  const page = await mount({ ...post, title: 'Spring menu', slug: 'menu' });
  await fill('#title', 'Summer menu');
  expect(q<HTMLInputElement>('#slug').value).toBe('menu');
  await page.unmount();
});

test('a title changed while a taken address was being refused keeps its own clean address', async () => {
  taken = ['monthly-meetup'];
  const page = await mount();
  const { promise, resolve } = Promise.withResolvers<void>();
  hold = promise;
  await fill('#title', 'Monthly meetup');
  await wait(AUTOSAVE_DELAY + 100);
  await fill('#title', 'September meetup');
  resolve();
  await wait(100);
  expect(q<HTMLInputElement>('#slug').value).toBe('september-meetup');
  expect(server.slug).toBe('september-meetup');
  await page.unmount();
});

test('an address with an ending follows the title again after a reload', async () => {
  const page = await mount({ ...post, title: 'Monthly meetup', slug: 'monthly-meetup-a1b2c3' });
  await fill('#title', 'October meetup');
  expect(q<HTMLInputElement>('#slug').value).toBe('october-meetup');
  await page.unmount();
});
