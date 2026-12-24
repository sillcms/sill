/// <reference types="bun" />
import './test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import type { ContentModel } from './content-model';
import { Route as TermsRoute } from './routes/_app/terms/index';
import { ContentLanguage, SlotContext } from './shell/Shell';
import { profileFor } from './test-capabilities';
import { BUILT_IN_MODEL, TAXONOMY_MODEL } from './test-content-model';
import type { AdminTerm } from './terms';
import { showToast } from './toast';
import { Toasts } from './Toasts';

// The real terms screen over a terms API that keeps what it is sent.

const realFetch = globalThis.fetch;
let model: ContentModel;
let terms: AdminTerm[] = [];
let sent: { request: string; body: unknown }[] = [];
let unmount = async () => {};

const term = (taxonomy: string, name: string, more: Partial<AdminTerm> = {}): AdminTerm => ({
  id: name.toLowerCase(),
  taxonomy,
  lang: 'en',
  slug: name.toLowerCase(),
  name,
  description: '',
  seo: {},
  translation_group: name.toLowerCase(),
  created_at: '',
  updated_at: '',
  position: 0,
  entry_count: 0,
  languages: ['en'],
  search_appearance: { own_title: false, own_description: false, noindex: false },
  ...more,
});

function answer(method: string, url: URL, body: Partial<AdminTerm> & { term_ids?: string[]; into_id?: string; lang?: string }): Response {
  const path = url.pathname.replace('/api/v1/admin', '');
  const id = /^\/terms\/([^/]+)/.exec(path)?.[1];
  if (path === '/content-model') return Response.json({ data: model });
  // As the API answers an editor.
  if (path === '/languages') return Response.json({ title: 'forbidden' }, { status: 403 });
  if (path === '/site') return Response.json({ data: { languages: [{ code: 'en' }, { code: 'he' }] } });
  if (path === '/terms' && method === 'GET') {
    const [taxonomy, lang] = [url.searchParams.get('taxonomy'), url.searchParams.get('lang')];
    const known = ['category', 'tag', ...(model.taxonomies ?? []).map((t) => t.key)];
    if (!known.some((k) => k === taxonomy)) return Response.json({ title: 'unknown taxonomy' }, { status: 422 });
    const data = terms.filter((t) => t.taxonomy === taxonomy && (!lang || t.lang === lang));
    return Response.json({ data, total: data.length });
  }
  if (path === '/terms/move') {
    const order = body.term_ids ?? [];
    terms.sort((a, b) => order.indexOf(a.id) - order.indexOf(b.id));
    return new Response(null, { status: 204 });
  }
  if (path === '/terms/bulk-translate') {
    const made = terms.filter((t) => body.term_ids?.includes(t.id)).map((t) => ({ ...t, id: `${t.id}-${body.lang}`, lang: body.lang ?? '' }));
    terms.push(...made);
    return Response.json({ data: made }, { status: 201 });
  }
  if (path.endsWith('/merge')) {
    terms = terms.filter((t) => t.id !== id);
    return Response.json({ data: { term: terms.find((t) => t.id === body.into_id), entries_moved: 2, redirect: null } });
  }
  if (path === '/terms') {
    const made = { ...term(body.taxonomy ?? '', body.name ?? ''), ...body };
    terms.push(made);
    return Response.json({ data: made }, { status: 201 });
  }
  if (id && method === 'PUT') {
    terms = terms.map((t) => (t.id === id ? { ...t, ...body } : t));
    return Response.json({ data: terms.find((t) => t.id === id), redirect: null });
  }
  if (id && method === 'DELETE') {
    terms = terms.filter((t) => t.id !== id);
    return new Response(null, { status: 204 });
  }
  return Response.json({ data: [] });
}

beforeEach(() => {
  model = TAXONOMY_MODEL;
  sent = [];
  terms = [term('category', 'News'), term('tag', 'Release'), term('topic', 'Climate'), term('topic', 'Energy'), term('area', 'North')];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      const method = init?.method ?? 'GET';
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      sent.push({ request: `${method} ${url.pathname.replace('/api/v1/admin', '')}`, body });
      return answer(method, url, body);
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(async () => {
  await unmount();
  unmount = async () => {};
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 30)));

async function open(url: string, who: Profile = profileFor('editor'), contentLanguage?: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(sessionQuery.queryKey, who);
  const { component, validateSearch } = TermsRoute.options;
  if (!component) throw new Error('the terms route has no component');
  const root = createRootRoute();
  const app = createRoute({ getParentRoute: () => root, id: '/_app', component: Outlet });
  const page = createRoute({ getParentRoute: () => app, path: '/terms/', validateSearch, component });
  const router = createRouter({ routeTree: root.addChildren([app.addChildren([page])]), history: createMemoryHistory({ initialEntries: [url] }), origin: 'http://localhost' });
  await router.load();
  const mounted = createRoot(document.body.appendChild(document.createElement('div')));
  // The New button renders into the shell's top bar.
  const action = document.body.appendChild(document.createElement('div'));
  unmount = () => act(async () => mounted.unmount());
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={queryClient}>
        <SlotContext.Provider value={{ action }}>
          <ContentLanguage.Provider value={contentLanguage}>
            <RouterProvider router={router} />
          </ContentLanguage.Provider>
        </SlotContext.Provider>
      </QueryClientProvider>,
    ),
  );
  await settle();
  return router;
}

const all = (selector: string) => [...document.querySelectorAll<HTMLElement>(selector)];
const nameOf = (el: HTMLElement) => el.getAttribute('aria-label') ?? el.textContent?.trim();
function named(selector: string, name: string): HTMLElement {
  const el = all(selector).find((e) => nameOf(e) === name);
  if (!el) throw new Error(`no ${selector} named ${name}, only ${all(selector).map(nameOf).join(', ')}`);
  return el;
}
async function click(selector: string, name: string) {
  await act(async () => named(selector, name).click());
  await settle();
}
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
function field(label: string): HTMLElement {
  const el = all('[role="dialog"] .ui-field').find((f) => f.querySelector('label, .ui-label')?.textContent === label);
  if (!el) throw new Error(`no ${label} field`);
  return el;
}
async function fill(label: string, value: string) {
  const input = field(label).querySelector('input');
  if (!input) throw new Error(`no ${label} input`);
  await act(async () => {
    input.value = value;
    // React skips an input event whose value its tracker already holds.
    if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue(`not ${value}`);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await settle();
}
async function choose(label: string, option: string) {
  await act(async () => field(label).querySelector('button')?.click());
  await settle();
  await click('[role="option"]', option);
}
async function menu(name: string, item: string) {
  await click('button', `Actions for ${name}`);
  await click('[role="menuitem"]', item);
}
const heading = () => document.querySelector('h1')?.textContent;
const tabs = () => all('[role="tab"]').map((t) => t.textContent);
const rows = () => all('tbody .tm-name').map((t) => t.textContent);
const hasParentField = () => all('[role="dialog"] .ui-label').some((l) => l.textContent === 'Parent');
const lastWrite = () => sent.filter((s) => !s.request.startsWith('GET')).at(-1);

test('without a declared taxonomy the screen has categories and tags', async () => {
  for (const without of [BUILT_IN_MODEL, { ...BUILT_IN_MODEL, taxonomies: [] }]) {
    model = without;
    await open('/terms');
    expect(heading()).toBe('Categories and tags');
    expect(tabs()).toEqual(['Categories', 'Tags']);
    expect(rows()).toEqual(['News']);
    await unmount();
  }
});

test('each declared taxonomy has a tab with its terms', async () => {
  const router = await open('/terms');
  expect(heading()).toBe('Taxonomies');
  expect(tabs()).toEqual(['Categories', 'Tags', 'Topics', 'Areas']);
  await click('[role="tab"]', 'Topics');
  expect(router.state.location.search).toMatchObject({ taxonomy: 'topic' });
  expect(named('[role="tab"]', 'Topics').getAttribute('aria-selected')).toBe('true');
  expect(rows()).toEqual(['Climate', 'Energy']);
  expect(named('table', 'Topics')).toBeDefined();
  expect(document.body.textContent).toContain('2 topics');
});

test('an address with a taxonomy the site does not have shows categories', async () => {
  await open('/terms?taxonomy=nope');
  expect(named('[role="tab"]', 'Categories').getAttribute('aria-selected')).toBe('true');
  expect(rows()).toEqual(['News']);
});

test('an editor creates a topic under another one, and the list shows the tree', async () => {
  await open('/terms?taxonomy=topic&lang=en');
  await click('button', 'New topic');
  await fill('Name', 'Policy');
  await choose('Parent', 'Climate');
  await click('[role="dialog"] button', 'Create');
  expect(lastWrite()).toMatchObject({ request: 'POST /terms', body: { taxonomy: 'topic', lang: 'en', slug: 'policy', name: 'Policy', parent_id: 'climate' } });
  expect(rows()).toEqual(['Climate', '— Policy', 'Energy']);
});

test('the first term of a taxonomy starts in the language of the top bar, with the languages of the site to choose from', async () => {
  terms = [];
  await open('/terms?taxonomy=topic', profileFor('editor'), 'he');
  await click('button', 'New topic');
  expect(field('Language').querySelector('input')?.value).toBe('he');
  expect(all('[role="dialog"] datalist option').map((o) => o.getAttribute('value'))).toEqual(['en', 'he']);
  expect(hasParentField()).toBe(true);
  await fill('Name', 'Climate');
  await click('[role="dialog"] button', 'Create');
  expect(lastWrite()).toMatchObject({ request: 'POST /terms', body: { taxonomy: 'topic', lang: 'he', name: 'Climate' } });
});

test('focus stays on a moved row while a message shows', async () => {
  await open('/terms?taxonomy=topic&lang=en');
  const messages = createRoot(document.body.appendChild(document.createElement('div')));
  await act(async () => messages.render(<Toasts />));
  await act(async () => showToast('Saved “Climate”.'));
  expect(document.querySelector('.ui-toast')).not.toBeNull();
  named('button', 'Move Climate down').focus();
  await click('button', 'Move Climate down');
  // The row reached the end, so its other button takes the focus.
  expect(document.activeElement?.getAttribute('aria-label')).toBe('Move Climate up');
  await act(async () => messages.unmount());
});

test('an editor renames, reorders, translates, merges and deletes topics', async () => {
  await open('/terms?taxonomy=topic&lang=en');
  await menu('Climate', 'Edit');
  expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Edit topic');
  await fill('Name', 'Weather');
  await click('[role="dialog"] button', 'Save');
  expect(lastWrite()).toMatchObject({ request: 'PUT /terms/climate', body: { taxonomy: 'topic', name: 'Weather' } });

  await click('button', 'Move Weather down');
  expect(lastWrite()).toEqual({ request: 'POST /terms/move', body: { term_ids: ['energy', 'climate'] } });
  expect(rows()).toEqual(['Energy', 'Weather']);

  await click('tbody label', 'Select Energy');
  await click('button', 'Translate…');
  await click('[role="menuitem"]', 'HE');
  expect(lastWrite()).toEqual({ request: 'POST /terms/bulk-translate', body: { term_ids: ['energy'], lang: 'he' } });

  await menu('Energy', 'Merge…');
  await choose('Merge into', 'Weather');
  await click('[role="dialog"] button', 'Merge');
  expect(lastWrite()).toEqual({ request: 'POST /terms/energy/merge', body: { into_id: 'climate' } });

  await menu('Weather', 'Delete…');
  expect(document.querySelector('[role="dialog"]')?.textContent).toContain('its child topics move to the top level');
  await click('[role="dialog"] button', 'Delete');
  expect(lastWrite()?.request).toBe('DELETE /terms/climate');
  expect(rows()).toEqual([]);
});

test('a flat taxonomy has no parent field and says nothing about children', async () => {
  await open('/terms?taxonomy=area&lang=en');
  await click('button', 'New area');
  expect(hasParentField()).toBe(false);
  await fill('Name', 'South');
  await click('[role="dialog"] button', 'Create');
  expect(lastWrite()?.body).not.toHaveProperty('parent_id');
  expect(rows()).toEqual(['North', 'South']);
  await menu('North', 'Delete…');
  expect(document.querySelector('[role="dialog"]')?.textContent).not.toContain('child');
});

test('a user without terms:manage gets no terms screen and asks the API for no terms', async () => {
  await open('/terms?taxonomy=topic', profileFor('author'));
  expect(document.querySelector('[role="alert"]')?.textContent).toBe('Only editors and administrators can manage taxonomies.');
  expect(tabs()).toEqual([]);
  expect(all('button')).toEqual([]);
  expect(sent.map((s) => s.request)).not.toContain('GET /terms');
});
