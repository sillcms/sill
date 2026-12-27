/// <reference types="bun" />
import './test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from './api';
import { runLimited } from './bulk';
import { contentModelQuery } from './content-model';
import type { Entry } from './entries';
import { LanguagePanel } from './editor/panels';
import { uploadMedia } from './media';
import { Route as TermsRoute } from './routes/_app/terms/index';
import { Route as TranslationsRoute } from './routes/_app/translations/index';
import { pageOwner } from './session-expiry';
import { profileFor } from './test-capabilities';
import { EVENT_MODEL } from './test-content-model';
import { addEntryTerm } from './terms';

const realFetch = globalThis.fetch;
const STORAGE = 'https://bucket.test/x';
let sent: string[] = [];
let hold: string | undefined;
let letGo: (answer: 'answered' | 'failed') => void = () => {};
const cleanups: (() => Promise<void>)[] = [];

const term = (id: string) => ({ id, taxonomy: 'tag', lang: 'en', slug: id, name: id, seo: {}, position: 0, entry_count: 0, languages: ['en'], search_appearance: {} });
const entry: Entry = {
  id: 'e1',
  type: 'post',
  slug: 's',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 't',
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
const languages = [
  { lang: 'en', name: 'English', entry_exists: true, entry_id: 'e1', title: 't', type: 'post', status: 'draft' },
  { lang: 'he', name: 'Hebrew', entry_exists: false },
];
function answerTo(request: string): Response {
  if (request === 'POST /media/uploads') return Response.json({ id: 'up1', method: 'PUT', upload_url: STORAGE, headers: {} });
  if (request === 'GET /terms') return Response.json({ data: [term('t1'), term('t2')], total: 2 });
  if (request === 'GET /site') return Response.json({ data: { languages: [] } });
  if (request === 'GET /entries/e1/terms') return Response.json({ data: [], version: 'v1' });
  if (request === 'GET /entries/e1') return Response.json({ data: entry });
  if (request === 'GET /entries/e1/translations') return Response.json({ data: languages });
  if (request === 'GET /translations') return Response.json({ data: [{ translation_group: 'g1', type: 'post', languages }] });
  if (request === 'GET /translations/summary') return Response.json({ data: languages.map(({ lang }) => ({ lang, done: 0, total: 1, not_started: 0, source_changed: 0, in_progress: 0, needs_review: 0 })) });
  return Response.json({ data: [] });
}

beforeEach(() => {
  sent = [];
  hold = undefined;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      const request = `${init?.method ?? 'GET'} ${url.origin === 'http://localhost' ? url.pathname.replace('/api/v1/admin', '') : url.href}`;
      sent.push(request);
      if (request === hold) {
        await new Promise<void>((resolve, reject) => {
          letGo = (answer) => (answer === 'answered' ? resolve() : reject(new TypeError('network down')));
        });
      }
      return answerTo(request);
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  pageOwner.leave();
  globalThis.fetch = realFetch;
});

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));
const file = (name: string) => new File(['x'], name, { type: 'image/png' });

// Opens a screen; the result clicks the button there that `text` names.
async function screen(url: string, text: string) {
  const root = createRootRoute();
  const app = createRoute({ getParentRoute: () => root, id: '/_app', component: Outlet });
  const terms = TermsRoute.options;
  const translations = TranslationsRoute.options;
  if (!terms.component || !translations.component) throw new Error('a route has no component');
  const children = [
    createRoute({ getParentRoute: () => app, path: '/terms/', validateSearch: terms.validateSearch, component: terms.component }),
    createRoute({ getParentRoute: () => app, path: '/translations/', validateSearch: translations.validateSearch, component: translations.component }),
    createRoute({
      getParentRoute: () => app,
      path: '/panel',
      component: () => <LanguagePanel entry={entry} readOnly={false} onBeforeTranslate={() => fetch('/api/v1/admin/saved')} onMarkUpToDate={() => {}} markingUpToDate={false} />,
    }),
  ];
  const router = createRouter({ routeTree: root.addChildren([app.addChildren(children)]), history: createMemoryHistory({ initialEntries: [url] }), defaultNotFoundComponent: () => null });
  await router.load();
  const host = document.body.appendChild(document.createElement('div'));
  const mounted = createRoot(host);
  cleanups.push(async () => {
    await act(async () => mounted.unmount());
    host.remove();
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(sessionQuery.queryKey, profileFor('administrator'));
  queryClient.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  );
  await settle();
  const button = [...host.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === text || el.textContent === text);
  if (!button) throw new Error(`no ${text} button`);
  return () => button.click();
}

const changes: [name: string, waitsFor: string, answer: 'answered' | 'failed', next: string, open: () => Promise<() => unknown>][] = [
  ['a tag change', 'GET /entries/e1/terms', 'answered', 'PUT /entries/e1/terms', async () => () => addEntryTerm('e1', 't1')],
  ['a moved term', 'GET /terms', 'answered', 'POST /terms/move', () => screen('/terms?taxonomy=tag&lang=en', 'Move t1 down')],
  ['a translation from the overview', 'GET /entries/e1', 'answered', 'POST /entries', () => screen('/translations', 'Translate into Hebrew')],
  ['a translation from the editor', 'GET /entries/e1', 'answered', 'POST /entries', () => screen('/panel', 'Create Hebrew translation')],
  ['a translation that first saves the entry', 'GET /saved', 'answered', 'POST /entries', () => screen('/panel', 'Create Hebrew translation')],
  ['an upload', `PUT ${STORAGE}`, 'answered', 'POST /media/uploads/up1/complete', async () => () => uploadMedia(file('a.png'))],
  ['the next upload after one that failed', `PUT ${STORAGE}`, 'failed', 'POST /media/uploads', async () => () => runLimited([file('a.png'), file('b.png')], 1, (one) => uploadMedia(one))],
];

for (const [name, waitsFor, answer, next, open] of changes) {
  const run = async (meanwhile: () => void, begin = () => pageOwner.open('u1')) => {
    const start = await open();
    begin();
    hold = waitsFor;
    void start();
    await settle();
    expect(sent.at(-1)).toBe(waitsFor);
    const before = sent.length;
    hold = undefined;
    meanwhile();
    letGo(answer);
    await settle();
    return sent.slice(before);
  };
  test(`${name} goes on while its page is open`, async () => {
    expect(await run(() => {})).toContain(next);
  });
  test(`${name} stops when its user signs out and in again before it wrote`, async () => {
    const after = await run(() => {
      pageOwner.leave();
      pageOwner.open('u1');
    });
    expect(after).not.toContain(next);
  });
  // An upload starts with a write, which is not even sent then.
  if (!waitsFor.startsWith('GET')) continue;
  test(`${name} begun while the page changes hands is not sent as the next user`, async () => {
    const after = await run(() => pageOwner.open('u2'), () => pageOwner.change());
    expect(after).not.toContain(next);
  });
}
