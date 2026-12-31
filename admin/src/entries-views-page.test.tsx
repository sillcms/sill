/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, jest, setDefaultTimeout, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { z } from 'zod';
import { createRoot } from 'react-dom/client';
import type { Profile } from './api';
import type { Entry, EntryInput, EntryPage } from './entries';
import { Route as EntriesRoute } from './routes/_app/entries';
import { ContentLanguage, SlotContext } from './shell/Shell';
import { EVENT_MODEL, EVENT_TYPE, field } from './test-content-model';

// These tests walk a whole page through many renders. A loaded machine can take
// longer over one than Bun's five seconds, which says nothing about the page.
// https://github.com/sillcms/sill/issues/739
setDefaultTimeout(120_000);

const realFetch = globalThis.fetch;
afterEach(() => {
  jest.useRealTimers();
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
  localStorage.clear();
});

const NEWS = '11111111-1111-4111-8111-111111111111';
const LIVE = '22222222-2222-4222-8222-222222222222';
const DRAFTS = '33333333-3333-4333-8333-333333333333';
const COLUMNS = [
  { id: 'stage', shown: true },
  { id: 'by', shown: true },
  { id: 'author', shown: false },
  { id: 'note', shown: false },
  { id: 'updated', shown: false },
  { id: 'tags', shown: false },
  { id: 'categories', shown: false },
  { id: 'lang', shown: false },
  { id: 'published', shown: false },
];

type ViewRow = { id: string; name: string; shared: boolean; can_edit: boolean; config: Record<string, unknown> };

function profile(role: Profile['role']): Profile {
  return {
    id: 'u1',
    email: 'a@example.com',
    name: 'Admin',
    role,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    display_name: '',
    time_zone: '',
    theme: 'system',
    avatar_media_id: null,
    avatar_url: null,
    email_managed_by: null,
    password_change_due: false,
    password_age_days: null,
    can_publish: true,
    capabilities: capabilitiesFor(role),
    edits_own_published: editsOwnPublished(role),
  };
}

// A small server: views, a default, columns per content type, and a log of the
// entry lists it was asked for.
function backend(
  over: {
    capabilities?: Profile['capabilities'];
    views?: ViewRow[];
    defaultId?: string | null;
    canSave?: boolean;
    columns?: Record<string, unknown[]>;
    model?: typeof EVENT_MODEL;
    modelReady?: Promise<void>;
    viewsReady?: Promise<void>;
    rows?: Partial<Entry>[];
    createReady?: Promise<void>;
    firstColumnWrite?: Promise<void>;
    links?: EntryPage['links'];
    sessionReady?: Promise<void>;
    // Answers a list of this type once the promise ends.
    listReady?: { type: string; ready: Promise<void> };
  } = {},
) {
  const state = {
    views: over.views ?? [
      { id: LIVE, name: 'Live news', shared: false, can_edit: true, config: { status: 'published', category: NEWS, type: 'post', columns: COLUMNS } },
      { id: DRAFTS, name: 'Drafts', shared: false, can_edit: true, config: { status: 'draft' } },
    ],
    defaultId: over.defaultId ?? null,
    canSave: over.canSave ?? true,
    columns: over.columns ?? {},
    lists: new Array<URLSearchParams>(),
    columnWrites: new Array<{ type: string; columns: unknown[] }>(),
    created: new Array<EntryInput>(),
    // The first column write waits for this; later writes answer at once.
    firstColumnWrite: over.firstColumnWrite,
    viewWrites: new Array<{ method: string; body: unknown }>(),
  };
  const ViewBody = z.object({ name: z.string(), shared: z.boolean().optional(), config: z.record(z.string(), z.unknown()) });
  const json = (body: unknown) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request, init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      const path = url.pathname.replace('/api/v1/admin', '');
      if (path === '/session') await over.sessionReady;
      if (path === '/session') return json({ data: { ...profile('administrator'), ...(over.capabilities && { capabilities: over.capabilities }) } });
      if (path === '/site') return json({ data: { name: 'Site', site_url: 'http://site.test', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }] } });
      if (path === '/content-model') {
        await over.modelReady;
        return json({ data: over.model ?? EVENT_MODEL });
      }
      if (path === '/entries' && init?.method === 'POST') {
        const body: EntryInput = JSON.parse(String(init.body));
        state.created.push(body);
        await over.createReady;
        return json({ data: { ...body, id: 'created1', status: 'draft', version: 1 } });
      }
      if (path === '/entries') {
        state.lists.push(url.searchParams);
        if (over.listReady && url.searchParams.get('type') === over.listReady.type) await over.listReady.ready;
        return json({
          data: over.rows ?? [],
          total: over.rows?.length ?? 0,
          links: over.links,
          status_counts: { draft: 0, scheduled: 0, published: 0, private: 0, trash: 0 },
          author_counts: [],
          tag_counts: [],
          category_counts: [{ id: NEWS, name: 'News', count: 3 }],
        });
      }
      const read = over.rows?.find((e) => path === `/entries/${e.id}`);
      if (read) return json({ data: read });
      if (path === '/entry-views' && init?.method === 'POST') {
        const body = ViewBody.parse(JSON.parse(String(init.body)));
        state.viewWrites.push({ method: 'POST', body });
        const row = { id: `44444444-4444-4444-8444-${String(state.views.length).padStart(12, '0')}`, name: body.name, shared: false, can_edit: true, config: body.config };
        state.views.push(row);
        return json({ data: { ...row, created_by: null, updated_by: null } });
      }
      const one = state.views.find((v) => path === `/entry-views/${v.id}`);
      if (one && init?.method === 'PUT') {
        const body = ViewBody.partial({ config: true }).parse(JSON.parse(String(init.body)));
        state.viewWrites.push({ method: 'PUT', body });
        Object.assign(one, body);
        return new Response(null, { status: 204 });
      }
      if (path === '/entry-views') {
        await over.viewsReady;
        const def = state.views.find((v) => v.id === state.defaultId) ?? null;
        return json({
          data: {
            views: state.views.map((v) => ({ ...v, created_by: null, updated_by: null })),
            total: state.views.length,
            default_view_id: state.defaultId,
            default_view: def,
            can_save: state.canSave,
            can_share: false,
          },
        });
      }
      if (path === '/entry-views/columns' && init?.method === 'PUT') {
        const body = z.object({ type: z.string(), columns: z.array(z.unknown()) }).parse(JSON.parse(String(init.body)));
        const held = state.firstColumnWrite;
        state.firstColumnWrite = undefined;
        await held;
        state.columns[body.type] = body.columns;
        state.columnWrites.push(body);
        return new Response(null, { status: 204 });
      }
      if (path === '/entry-views/columns') {
        const type = url.searchParams.get('type') ?? 'all';
        return json({ data: { type, columns: state.columns[type] ?? [] } });
      }
      return json({ data: [], total: 0 });
    },
    { preconnect: () => undefined },
  );
  return state;
}

async function mount(initial: string | string[]) {
  const component = EntriesRoute.options.component;
  if (!component) throw new Error('the entries route has no component');
  const root = createRootRoute();
  const route = createRoute({
    getParentRoute: () => root,
    path: '/entries',
    validateSearch: EntriesRoute.options.validateSearch,
    component,
  });
  const created = createRoute({ getParentRoute: () => root, path: '/entries/$id', component: () => <p>Editor</p> });
  const router = createRouter({ routeTree: root.addChildren([route, created]), history: createMemoryHistory({ initialEntries: Array.isArray(initial) ? initial : [initial] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const host = document.createElement('div');
  const action = document.createElement('div');
  document.body.append(action, host);
  const reactRoot = createRoot(host);
  await act(async () => {
    reactRoot.render(
      <QueryClientProvider client={client}>
        <ContentLanguage.Provider value="en">
          <SlotContext.Provider value={{ action }}>
            <RouterProvider router={router} />
          </SlotContext.Provider>
        </ContentLanguage.Provider>
      </QueryClientProvider>,
    );
  });
  return { host, router, unmount: () => act(async () => reactRoot.unmount()) };
}

// Renders until done holds. The deadline only ends a wait that can never finish.
async function settle(done: () => boolean) {
  const deadline = Date.now() + 60_000;
  while (!done() && Date.now() < deadline) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  }
  expect(done()).toBe(true);
}

const lastList = (s: ReturnType<typeof backend>) => s.lists.at(-1);
// The named column headers, left to right, without the checkbox and action cells.
const headers = (host: HTMLElement) =>
  [...host.querySelectorAll('thead th:not(.el-ck):not(.el-act)')].map((th) => th.textContent?.trim() ?? '');

const searchInput = () => document.querySelector<HTMLInputElement>('input[aria-label="Search entries"]');
const inputValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;

async function flushMicrotasks() {
  for (let i = 0; i < 10; i++) await act(async () => Promise.resolve());
}

async function typeInSearch(text: string, replace = false) {
  await act(async () => {
    const box = searchInput();
    if (!box || !inputValue) throw new Error('no search input');
    box.focus();
    inputValue.call(box, replace ? text : `${box.value}${text}`);
    box.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

async function advanceSearchClock(ms: number) {
  await act(async () => {
    jest.advanceTimersByTime(ms);
    await Promise.resolve();
  });
  await flushMicrotasks();
}

test('Back within the search pause cancels the abandoned search', async () => {
  jest.useFakeTimers();
  const server = backend();
  const page = await mount(['/entries?q=before', '/entries']);
  try {
    await flushMicrotasks();
    await typeInSearch('new', true);
    await act(async () => page.router.history.back());
    await flushMicrotasks();
    expect(searchInput()?.value).toBe('before');

    await advanceSearchClock(300);
    expect(server.lists.some((params) => params.get('q') === 'new')).toBe(false);
    expect(page.router.state.location.search.q).toBe('before');
    expect(searchInput()?.value).toBe('before');
  } finally {
    await page.unmount();
  }
});

test('leaving the entries page cancels a pending search', async () => {
  jest.useFakeTimers();
  const server = backend();
  const page = await mount('/entries');
  await flushMicrotasks();
  await typeInSearch('new', true);
  const entries = page.router.history.length;
  await page.unmount();

  await advanceSearchClock(300);
  expect(server.lists.some((params) => params.get('q') === 'new')).toBe(false);
  expect(page.router.history.length).toBe(entries);
});

test('searching while typing waits the full pause, keeps focus and replaces history', async () => {
  jest.useFakeTimers();
  const server = backend();
  const page = await mount('/entries');
  try {
    await flushMicrotasks();

    await typeInSearch('w');
    await advanceSearchClock(299);
    expect(server.lists.some((params) => params.get('q') === 'w')).toBe(false);
    expect(document.activeElement).toBe(searchInput());
    await advanceSearchClock(1);
    expect(lastList(server)?.get('q')).toBe('w');
    expect(page.router.history.length).toBe(1);
    expect(document.activeElement).toBe(searchInput());

    await typeInSearch('i');
    await advanceSearchClock(299);
    expect(server.lists.some((params) => params.get('q') === 'wi')).toBe(false);
    await advanceSearchClock(1);
    expect(lastList(server)?.get('q')).toBe('wi');
    expect(page.router.history.length).toBe(1);
    expect(document.activeElement).toBe(searchInput());
  } finally {
    await page.unmount();
  }
});

test('Enter searches before the pause ends and pushes history', async () => {
  jest.useFakeTimers();
  const server = backend();
  const page = await mount('/entries');
  try {
    await flushMicrotasks();
    await typeInSearch('open', true);
    await act(async () => {
      const box = searchInput();
      if (!box) throw new Error('no search input');
      box.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    await flushMicrotasks();

    expect(lastList(server)?.get('q')).toBe('open');
    expect(page.router.history.length).toBe(2);
    expect(document.activeElement).toBe(searchInput());
  } finally {
    await page.unmount();
  }
});

test('a bookmarked view applies its saved filters and columns, and a reload follows the current saved view', async () => {
  const server = backend();
  const first = await mount(`/entries?view=${LIVE}`);
  await settle(() => lastList(server)?.get('status') === 'published');
  const list = lastList(server);
  expect(list?.get('category')).toBe(NEWS);
  expect(list?.get('type')).toBe('post');
  expect(first.host.textContent).toContain('Live news');
  await settle(() => !headers(first.host).includes('Author') && headers(first.host).length > 0);
  expect(headers(first.host).slice(0, 3)).toEqual(['Name', 'Stage', 'Updated by']);
  expect(headers(first.host)).not.toContain('Author');
  await first.unmount();

  // The view is overwritten elsewhere; the same bookmark opens the new filters.
  const live = server.views[0];
  if (live) live.config = { status: 'private' };
  server.lists.length = 0;
  const second = await mount(`/entries?view=${LIVE}`);
  await settle(() => lastList(server)?.get('status') === 'private');
  expect(lastList(server)?.get('category')).toBeNull();
  await second.unmount();
});

test('a view in the address beats the default; the default opens an address with no filters', async () => {
  const server = backend({ defaultId: DRAFTS });
  const bookmark = await mount(`/entries?view=${LIVE}`);
  await settle(() => lastList(server)?.get('status') === 'published');
  expect(bookmark.router.state.location.search).toMatchObject({ view: LIVE });
  await bookmark.unmount();

  server.lists.length = 0;
  const plain = await mount('/entries');
  await settle(() => lastList(server)?.get('status') === 'draft');
  expect(plain.router.state.location.search).toMatchObject({ view: DRAFTS });
  await plain.unmount();
});

test('an address naming a view that is gone falls back to the plain list', async () => {
  const server = backend();
  const gone = await mount('/entries?view=99999999-9999-4999-8999-999999999999');
  await settle(() => !('view' in gone.router.state.location.search) && server.lists.length > 0);
  expect(lastList(server)?.get('status')).toBeNull();
  await gone.unmount();
});

test('All entries clears every filter the saved view brought, content type included', async () => {
  const server = backend({ defaultId: LIVE });
  const page = await mount('/entries');
  await settle(() => lastList(server)?.get('type') === 'post');
  const picker = [...page.host.querySelectorAll('button')].find((b) => b.textContent?.includes('Live news'));
  if (!picker) throw new Error('no view picker');
  await act(async () => {
    picker.click();
  });
  await settle(() => [...document.querySelectorAll('[role="menuitem"]')].some((m) => m.textContent === 'All entries'));
  const all = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((m) => m.textContent === 'All entries');
  await act(async () => {
    all?.click();
  });
  await settle(() => lastList(server)?.get('status') === null && lastList(server)?.get('type') === null);
  expect(lastList(server)?.get('category')).toBeNull();
  expect(page.router.state.location.search).not.toHaveProperty('view');
  await page.unmount();
});

test('a person who may not save preferences is not offered Save view', async () => {
  const server = backend({ canSave: false });
  const page = await mount('/entries');
  await settle(() => server.lists.length > 0);
  await press(page.host, 'All entries');
  const items = () => [...document.querySelectorAll('[role="menuitem"]')].map((m) => m.textContent);
  await settle(() => items().includes('Live news'));
  expect(items().some((t) => t?.startsWith('Save view'))).toBe(false);
  await page.unmount();
});

test('column choices are read from and saved to the server for the content type', async () => {
  const server = backend({ columns: { page: COLUMNS } });
  const pages = await mount('/entries?type=page');
  await settle(() => !headers(pages.host).includes('Author') && headers(pages.host).length > 0);
  expect(headers(pages.host).slice(0, 3)).toEqual(['Name', 'Stage', 'Updated by']);
  await pages.unmount();

  // Posts have no choice of their own, so they show the defaults.
  const posts = await mount('/entries?type=post');
  await settle(() => headers(posts.host).includes('Author'));
  expect(headers(posts.host)).not.toEqual(headers(pages.host));
  await posts.unmount();
  expect(server.columnWrites).toEqual([]);
});

// Clicks the page's button whose text includes the given words, once it shows.
async function press(host: HTMLElement, text: string) {
  const button = () => [...host.querySelectorAll<HTMLElement>('button')].find((b) => b.textContent?.includes(text));
  await settle(() => button() !== undefined);
  await click(button());
}

// Clicks the open menu's item with exactly this text.
async function choose(text: string) {
  const items = () => [...document.querySelectorAll<HTMLElement>('[role^="menuitem"]')];
  await settle(() => items().some((m) => m.textContent?.trim().startsWith(text)));
  await act(async () => {
    items()
      .find((m) => m.textContent?.trim().startsWith(text))
      ?.click();
  });
}

// The View menu's column controls; the menu must be open.
const columnSwitch = (label: string) =>
  [...document.querySelectorAll<HTMLElement>('[role="switch"]')].find((s) => s.closest("label")?.textContent?.trim() === `Show ${label}`)?.closest("label");
async function click(el: HTMLElement | null | undefined) {
  if (!el) throw new Error('no control');
  await act(async () => {
    el.click();
  });
}
async function openColumns(host: HTMLElement) {
  const view = [...host.querySelectorAll<HTMLElement>('button')].find((b) => b.textContent?.trim() === 'View');
  await click(view);
  await settle(() => document.body.textContent?.includes('Always shown') === true);
}

async function closeColumns() {
  await act(async () => {
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  });
  await settle(() => document.body.textContent?.includes('Always shown') !== true);
}

test('hiding Author, showing Tags and moving Updated by up is kept on the server and survives a reload', async () => {
  const server = backend();
  const first = await mount('/entries');
  await settle(() => headers(first.host).includes('Author'));
  expect(headers(first.host)).not.toContain('Tags');
  await openColumns(first.host);
  await click(columnSwitch('Author'));
  await settle(() => server.columnWrites.length === 1 && !headers(first.host).includes('Author'));
  await click(columnSwitch('Tags'));
  await settle(() => server.columnWrites.length === 2 && headers(first.host).includes('Tags'));
  await click(document.querySelector<HTMLElement>('[aria-label="Move Updated by up"]'));
  await settle(() => server.columnWrites.length === 3);
  const saved = server.columns.all;
  expect(server.columnWrites.at(-1)?.type).toBe('all');
  expect(saved?.slice(0, 6)).toEqual([
    { id: 'stage', shown: true },
    { id: 'author', shown: false },
    { id: 'by', shown: true },
    { id: 'note', shown: true },
    { id: 'updated', shown: true },
    { id: 'tags', shown: true },
  ]);
  await first.unmount();
  document.body.innerHTML = '';

  const again = await mount('/entries');
  await settle(() => headers(again.host).includes('Tags'));
  expect(headers(again.host)).toEqual(['Name', 'Stage', 'Updated by', 'Revision note', 'Updated', 'Tags']);
  await again.unmount();
});

test('two quick column changes are stored in the order they were made', async () => {
  // The first save is held; the second must not land before it and be undone.
  const first = Promise.withResolvers<void>();
  const server = backend({ firstColumnWrite: first.promise });
  const page = await mount('/entries');
  await settle(() => headers(page.host).includes('Author'));
  await openColumns(page.host);
  await click(columnSwitch('Author'));
  await settle(() => !headers(page.host).includes('Author'));
  // The first save is still on its way when the second change is made.
  expect(server.columnWrites).toEqual([]);
  await click(columnSwitch('Tags'));
  await settle(() => headers(page.host).includes('Tags'));
  expect(server.columnWrites).toEqual([]);
  first.resolve();
  await settle(() => server.columnWrites.length === 2);
  await settle(() => headers(page.host).includes('Tags'));
  expect(server.columns.all).toContainEqual({ id: 'tags', shown: true });
  expect(server.columns.all).toContainEqual({ id: 'author', shown: false });
  expect(headers(page.host)).not.toContain('Author');
  await page.unmount();
});

test('reopening a view drops column edits that were never saved to it', async () => {
  backend();
  const page = await mount(`/entries?view=${LIVE}`);
  await settle(() => headers(page.host).length > 0 && !headers(page.host).includes('Author'));
  await openColumns(page.host);
  await click(columnSwitch('Author'));
  await settle(() => headers(page.host).includes('Author'));
  await closeColumns();

  await press(page.host, 'Live news');
  await choose('All entries');
  await settle(() => !('view' in page.router.state.location.search));
  await press(page.host, 'All entries');
  await choose('Live news');
  await settle(() => page.router.state.location.search.view === LIVE);
  await settle(() => !headers(page.host).includes('Author'));
  expect(headers(page.host).slice(0, 3)).toEqual(['Name', 'Stage', 'Updated by']);
  await page.unmount();
});

test('a view saved with Published, News and its own columns reopens exactly that through the picker', async () => {
  const server = backend({ views: [] });
  const page = await mount('/entries');
  await settle(() => headers(page.host).includes('Author'));

  await press(page.host, 'Stage');
  await choose('Published');
  await settle(() => lastList(server)?.get('status') === 'published');
  await press(page.host, 'Category');
  await choose('News');
  await settle(() => lastList(server)?.get('category') === NEWS);
  await openColumns(page.host);
  await click(columnSwitch('Author'));
  await settle(() => server.columnWrites.length === 1 && !headers(page.host).includes('Author'));
  await click(document.querySelector<HTMLElement>('[aria-label="Move Updated by up"]'));
  await settle(() => server.columnWrites.length === 2);
  await closeColumns();

  await press(page.host, 'All entries');
  await choose('Save view');
  await settle(() => document.querySelector('form.el-views-form input') !== null);
  const name = document.querySelector<HTMLInputElement>('form.el-views-form input');
  await act(async () => {
    if (!name) return;
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(name, 'Published news');
    name.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await act(async () => {
    document.querySelector<HTMLElement>('form.el-views-form button[type="submit"]')?.click();
  });
  await settle(() => server.views.length === 1);
  const stored = server.views[0];
  expect(stored?.name).toBe('Published news');
  expect(stored?.config).toMatchObject({ status: 'published', category: NEWS });
  expect(z.array(z.object({ id: z.string() })).parse(stored?.config.columns).map((c) => c.id).slice(0, 4)).toEqual(['stage', 'author', 'by', 'note']);
  await settle(() => page.router.state.location.search.view === stored?.id);

  // Leave the view, and change the columns outside it.
  await press(page.host, 'Published news');
  await choose('All entries');
  await settle(() => lastList(server)?.get('status') === null && lastList(server)?.get('category') === null);
  await openColumns(page.host);
  await click(columnSwitch('Author'));
  await settle(() => headers(page.host).includes('Author'));
  await closeColumns();

  // Reopening it brings back its filters and its columns, not the newer ones.
  await press(page.host, 'All entries');
  await choose('Published news');
  await settle(() => lastList(server)?.get('status') === 'published' && lastList(server)?.get('category') === NEWS);
  await settle(() => !headers(page.host).includes('Author'));
  expect(headers(page.host)).toEqual(['Name', 'Stage', 'Updated by', 'Revision note', 'Updated']);
  await page.unmount();
});

test('a declared type has its own list, whose New asks for the required fields first', async () => {
  const server = backend();
  const page = await mount('/entries?type=event');
  await settle(() => lastList(server)?.get('type') === 'event');
  await settle(() => page.host.querySelector('h1')?.textContent === 'Events');
  const action = () => document.querySelector<HTMLButtonElement>('.el-new-full');
  await settle(() => action()?.textContent === 'New event' && !action()?.disabled);
  await act(async () => action()?.click());
  await settle(() => page.router.state.location.pathname === '/entries/new');
  expect(page.router.state.location.search).toMatchObject({ type: 'event' });
  await page.unmount();
});

const talk = { id: 'e1', type: 'event', slug: 'talk', lang: 'en', status: 'draft', title: 'Talk', updated_at: '2026-12-01T10:00:00Z' } as const;

test('a declared type lists the columns its code declares and sorts by the ones it may', async () => {
  const server = backend({ rows: [{ ...talk, fields: { venue: 'Town hall', starts_on: '2027-01-31' } }] });
  const page = await mount('/entries?type=event');
  await settle(() => page.host.querySelector('tbody .el-title') !== null);
  expect(headers(page.host)).toEqual(['Name', 'Venue', 'Starts on']);
  expect([...page.host.querySelectorAll('tbody .el-field')].map((el) => el.textContent)).toEqual(['Town hall', 'Jan 31, 2027']);
  expect(page.host.querySelector('.el-ph p')?.textContent).toBe('1 event');
  const sorts = () => [...page.host.querySelectorAll<HTMLButtonElement>('thead .ui-sort')];
  expect(sorts().map((el) => el.textContent?.trim())).toEqual(['Name', 'Starts on']);
  await act(async () => sorts()[1]?.click());
  await settle(() => lastList(server)?.get('sort') === 'fields.starts_on');
  await act(async () => sorts()[1]?.click());
  await settle(() => lastList(server)?.get('sort') === '-fields.starts_on');
  await page.unmount();
});

test('a sort the content model does not offer is dropped from the address, not sent', async () => {
  const server = backend();
  const page = await mount('/entries?type=event&sort=fields.venue');
  await settle(() => page.host.querySelector('.el-state') !== null);
  expect(server.lists.map((l) => l.get('sort'))).toEqual([null]);
  await settle(() => !page.router.state.location.href.includes('sort='));
  expect(page.router.state.location.search).toEqual({ page: 1, type: 'event' });
  await page.unmount();
});

test('a sort stays in the address until the model and the account both say the type has none', async () => {
  const down = Promise.reject(new Error('down'));
  down.catch(() => {});
  backend({ modelReady: down });
  const broken = await mount('/entries?type=event&sort=fields.starts_on');
  await settle(() => broken.host.querySelector('.el-state') !== null);
  expect(broken.router.state.location.search).toMatchObject({ sort: 'fields.starts_on' });
  await broken.unmount();

  const [sessionReady, signIn] = gate();
  const note = field('budget_note', 'text', { admin_only: true, sortable: true });
  const server = backend({ sessionReady, model: { ...EVENT_MODEL, types: [{ ...EVENT_TYPE, fields: [note] }] } });
  const slow = await mount('/entries?type=event&sort=fields.budget_note');
  await settle(() => slow.host.querySelector('.el-state') !== null);
  expect(slow.router.state.location.search).toMatchObject({ sort: 'fields.budget_note' });
  signIn();
  await settle(() => lastList(server)?.get('sort') === 'fields.budget_note');
  expect(slow.router.state.location.search).toMatchObject({ sort: 'fields.budget_note' });
  await slow.unmount();
});

test('the list of another type does not start as the list before it', async () => {
  for (const rows of [[talk], []]) {
    const [ready, sendList] = gate();
    backend({ rows, listReady: { type: 'person', ready } });
    const page = await mount('/entries?type=event');
    const skeleton = () => page.host.querySelector('.el-skel') !== null;
    await settle(() => page.host.querySelector('.el-ph p')?.textContent === `${rows.length} event${rows.length === 1 ? '' : 's'}`);
    await act(async () => page.router.navigate({ to: '/entries', search: { type: 'person' } }));
    await settle(() => page.host.querySelector('h1')?.textContent === 'People');
    expect([skeleton(), page.host.querySelector('.el-title'), page.host.querySelector('.el-state')]).toEqual([true, null, null]);
    expect(page.host.querySelector('.el-ph p')?.textContent?.trim()).toBe('');
    sendList();
    await settle(() => !skeleton());
    await page.unmount();
  }
});

test('a reference column shows titles, and a deleted one as missing', async () => {
  localStorage.setItem('sill.entries.columns', JSON.stringify({ event: [{ id: 'speakers', shown: true }] }));
  backend({
    rows: [{ ...talk, fields: { speakers: ['p1', 'gone', 'shut', 'p4'] } }],
    links: { p1: { title: 'Ada', status: 'draft', lang: 'en' }, shut: { restricted: true } },
  });
  const page = await mount('/entries?type=event');
  await settle(() => page.host.querySelector('tbody .el-field') !== null);
  expect(page.host.querySelector('tbody .el-field')?.textContent).toBe("Ada, Missing, Entry you can't open +1");
  await page.unmount();
});

test('the Revision note column keeps the last note apart from why the scheduler did not publish', async () => {
  const reason = 'slug would take over a content list or a language home page';
  backend({
    rows: [
      { id: 'e1', type: 'post', slug: 'prices', title: 'Prices', status: 'draft', revision_note: 'New prices', schedule_failure_reason: reason, updated_at: '2026-01-01T00:00:00Z' },
    ],
  });
  const { host, unmount } = await mount('/entries');
  await settle(() => host.querySelector('td.el-note') !== null);
  const lines = [...(host.querySelector('td.el-note')?.childNodes ?? [])].map((n) => n.textContent);
  expect(lines).toEqual(['New prices', `Scheduler: not published, ${reason}`]);
  await unmount();
});

test('an address with a type nobody declared opens the list', async () => {
  backend({ rows: [] });
  const page = await mount('/entries?type=constructor');
  await settle(() => page.host.querySelector('.el-state') !== null);
  expect(headers(page.host)).toContain('Name');
  await page.unmount();
});

test('columns chosen for a declared type come back after a reload', async () => {
  const server = backend({ rows: [talk] });
  const first = await mount('/entries?type=event');
  await settle(() => first.host.querySelector('.el-view-btn') !== null && headers(first.host).includes('Venue'));
  await act(async () => first.host.querySelector<HTMLButtonElement>('.el-view-btn')?.click());
  const seats = () => [...document.querySelectorAll<HTMLElement>('.el-col')].find((el) => el.querySelector('.el-grow')?.textContent === 'Seats');
  await settle(() => seats() !== undefined);
  await act(async () => seats()?.querySelector<HTMLElement>('input')?.click());
  await settle(() => headers(first.host).includes('Seats'));
  await first.unmount();
  document.body.innerHTML = '';
  const second = await mount('/entries?type=event');
  await settle(() => headers(second.host).includes('Seats'));
  expect(headers(second.host)).toEqual(['Name', 'Venue', 'Starts on', 'Seats']);
  // The API keeps column choices for posts, pages and all entries only.
  expect(server.columnWrites).toEqual([]);
  await second.unmount();
});

test('an admin-only field is no column or sort for someone who may not read entries', async () => {
  const note = field('budget_note', 'text', { admin_only: true, sortable: true });
  const secret = { ...EVENT_TYPE, fields: [note], list_columns: ['title', 'budget_note'] };
  const server = backend({ model: { ...EVENT_MODEL, types: [secret] }, capabilities: ['entries:create'] });
  const page = await mount('/entries?type=event&sort=fields.budget_note');
  await settle(() => page.host.querySelector('.el-state') !== null);
  expect(headers(page.host)).toEqual(['Name']);
  expect(server.lists.map((l) => l.get('sort'))).toEqual([null]);
  await settle(() => !('sort' in page.router.state.location.search));
  await page.unmount();
});

test('a view of a declared type is saved with its type, sort and columns', async () => {
  const server = backend({ rows: [talk], views: [] });
  const page = await mount('/entries?type=event&sort=fields.starts_on');
  await settle(() => headers(page.host).includes('Venue') && page.host.querySelector('.el-views-btn') !== null);
  await press(page.host, 'All entries');
  await choose('Save view…');
  await settle(() => document.querySelector('form.el-views-form input') !== null);
  await act(async () => {
    const name = document.querySelector<HTMLInputElement>('form.el-views-form input');
    if (!name) return;
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(name, 'Next events');
    name.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await act(async () => document.querySelector<HTMLFormElement>('form.el-views-form')?.requestSubmit());
  await settle(() => server.viewWrites.length === 1);
  const Written = z.object({ config: z.object({ type: z.string(), sort: z.string(), columns: z.array(z.object({ id: z.string(), shown: z.boolean() })) }) });
  const { config } = Written.parse(server.viewWrites[0]?.body);
  expect([config.type, config.sort]).toEqual(['event', 'fields.starts_on']);
  expect(config.columns.filter((c) => c.shown).map((c) => c.id)).toEqual(['venue', 'starts_on']);
  await page.unmount();
});

test('a type whose only required field is a switch creates it switched off', async () => {
  const switches = { ...EVENT_TYPE, fields: [field('online', 'boolean', { required: true })] };
  const model = { ...EVENT_MODEL, types: EVENT_MODEL.types.map((t) => (t.key === 'event' ? switches : t)) };
  const server = backend({ model });
  const page = await mount('/entries?type=event');
  const action = () => document.querySelector<HTMLButtonElement>('.el-new-full');
  await settle(() => action()?.textContent === 'New event' && !action()?.disabled);
  await act(async () => action()?.click());
  await settle(() => server.created.length === 1);
  expect(server.created[0]?.fields).toEqual({ online: false });
  await page.unmount();
});

// A promise and the function that ends it.
function gate(): [Promise<void>, () => void] {
  let open = () => {};
  const opened = new Promise<void>((resolve) => {
    open = resolve;
  });
  return [opened, open];
}

test('New waits until the type is known', async () => {
  const [modelReady, sendModel] = gate();
  const server = backend({ modelReady });
  const page = await mount('/entries?type=event');
  const action = () => document.querySelector<HTMLButtonElement>('.el-new-full');
  await settle(() => lastList(server)?.get('type') === 'event' && action() !== null);
  expect(action()?.disabled).toBe(true);
  expect(document.querySelector<HTMLButtonElement>('.el-new-icon')?.disabled).toBe(true);
  sendModel();
  await settle(() => action()?.textContent === 'New event' && !action()?.disabled);
  await act(async () => action()?.click());
  await settle(() => page.router.state.location.pathname === '/entries/new');
  expect(server.created).toEqual([]);
  await page.unmount();
});

test('New waits for the view in the address, which decides the type', async () => {
  const [viewsReady, sendViews] = gate();
  const pages = { id: LIVE, name: 'Live pages', shared: false, can_edit: true, config: { type: 'page' } };
  const server = backend({ viewsReady, views: [pages] });
  const page = await mount(`/entries?view=${LIVE}`);
  const action = () => document.querySelector<HTMLButtonElement>('.el-new-full');
  await settle(() => action() !== null && page.host.querySelector('h1') !== null);
  await act(async () => new Promise((resolve) => setTimeout(resolve, 20)));
  expect(action()?.disabled).toBe(true);
  sendViews();
  await settle(() => action()?.textContent === 'New page' && !action()?.disabled);
  await act(async () => action()?.click());
  await settle(() => server.created.length === 1);
  expect(server.created[0]?.type).toBe('page');
  await page.unmount();
});

test('an entry New creates after the person left the list does not take them to it', async () => {
  const [createReady, answer] = gate();
  const server = backend({ createReady });
  const page = await mount('/entries?type=post');
  const action = () => document.querySelector<HTMLButtonElement>('.el-new-full');
  await settle(() => action()?.textContent === 'New post' && !action()?.disabled);
  await act(async () => action()?.click());
  await settle(() => server.created.length === 1);
  await act(async () => page.router.history.push('/entries/other'));
  await settle(() => page.host.textContent === 'Editor');
  answer();
  await act(async () => new Promise((resolve) => setTimeout(resolve, 50)));
  expect(page.router.state.location.pathname).toBe('/entries/other');
  await page.unmount();
});

test('an entry New creates after the person opened another view does not take them out of it', async () => {
  const [createReady, answer] = gate();
  const pages = { id: LIVE, name: 'Live pages', shared: false, can_edit: true, config: { type: 'page' } };
  const server = backend({ createReady, views: [pages] });
  const page = await mount('/entries');
  const action = () => document.querySelector<HTMLButtonElement>('.el-new-full');
  await settle(() => action() !== null && !action()?.disabled);
  await act(async () => action()?.click());
  await settle(() => server.created.length === 1);
  await act(async () => page.router.history.push(`/entries?view=${LIVE}`));
  await settle(() => page.router.state.location.search.view === LIVE);
  answer();
  await act(async () => new Promise((resolve) => setTimeout(resolve, 50)));
  expect(page.router.state.location.pathname).toBe('/entries');
  await page.unmount();
});

test('an entry New creates while quick edit is open does not close it', async () => {
  const [createReady, answer] = gate();
  const row: Entry = {
    id: 'e1',
    type: 'post',
    slug: 'winter-menu',
    lang: 'en',
    translation_group: 'g1',
    author_id: 'u1',
    status: 'draft',
    title: 'Winter menu',
    body: [],
    seo: {},
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    translation_status: 'done',
    source_changed: false,
    comments_closed: false,
    excerpt: '',
    version: 1,
  };
  const server = backend({ createReady, rows: [row] });
  const page = await mount('/entries?type=post');
  const action = () => document.querySelector<HTMLButtonElement>('.el-new-full');
  const menu = () => document.querySelector<HTMLButtonElement>('[aria-label="Actions for Winter menu"]');
  const quickEdit = () => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.trim() === 'Quick edit');
  await settle(() => menu() !== null && !action()?.disabled);
  await act(async () => action()?.click());
  await settle(() => server.created.length === 1);
  await act(async () => menu()?.click());
  await settle(() => quickEdit() !== undefined);
  await act(async () => quickEdit()?.click());
  await settle(() => document.querySelector('[role="dialog"]')?.textContent?.includes('Quick edit') === true);
  answer();
  await act(async () => new Promise((resolve) => setTimeout(resolve, 50)));
  expect(page.router.state.location.pathname).toBe('/entries');
  await page.unmount();
});

test('New without a form leaves the defaults to the API', async () => {
  const fields = [field('online', 'boolean', { required: true }), field('city', 'text', { default: 'Haifa' }), field('free', 'boolean', { required: true, default: true })];
  const model = { ...EVENT_MODEL, types: EVENT_MODEL.types.map((t) => (t.key === 'event' ? { ...EVENT_TYPE, fields } : t)) };
  const server = backend({ model });
  const page = await mount('/entries?type=event');
  const action = () => document.querySelector<HTMLButtonElement>('.el-new-full');
  await settle(() => action()?.textContent === 'New event' && !action()?.disabled);
  await act(async () => action()?.click());
  await settle(() => server.created.length === 1);
  expect(server.created[0]?.fields).toEqual({ online: false });
  await page.unmount();
});

test('a user who may not create entries is offered no New', async () => {
  const server = backend({ capabilities: ['entries:read'] });
  const page = await mount('/entries?type=event');
  await settle(() => lastList(server)?.get('type') === 'event' && page.host.querySelector('h1')?.textContent === 'Events');
  expect(document.querySelector('.el-new-full')).toBeNull();
  await page.unmount();
});

test('renaming a view sends its name alone, so nothing it saved is lost', async () => {
  const server = backend();
  const page = await mount(`/entries?view=${LIVE}`);
  await press(page.host, 'Live news');
  await choose('Rename…');
  await settle(() => document.querySelector('form.el-views-form input') !== null);
  const name = document.querySelector<HTMLInputElement>('form.el-views-form input');
  await act(async () => {
    if (!name) return;
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(name, 'Newsroom');
    name.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await click(document.querySelector<HTMLElement>('form.el-views-form button[type="submit"]'));
  await settle(() => server.viewWrites.length === 1);
  expect(server.viewWrites).toEqual([{ method: 'PUT', body: { name: 'Newsroom' } }]);
  await page.unmount();
});
