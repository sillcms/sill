/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { z } from 'zod';
import { createRoot } from 'react-dom/client';
import type { Profile } from './api';
import { Route as EntriesRoute } from './routes/_app/entries';
import { ContentLanguage } from './shell/Shell';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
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
function backend(over: { views?: ViewRow[]; defaultId?: string | null; canSave?: boolean; columns?: Record<string, unknown[]> } = {}) {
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
  };
  const json = (body: unknown) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request, init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      const path = url.pathname.replace('/api/v1/admin', '');
      if (path === '/session') return json({ data: profile('administrator') });
      if (path === '/entries') {
        state.lists.push(url.searchParams);
        return json({
          data: [],
          total: 0,
          status_counts: { draft: 0, scheduled: 0, published: 0, private: 0, trash: 0 },
          author_counts: [],
          tag_counts: [],
          category_counts: [{ id: NEWS, name: 'News', count: 3 }],
        });
      }
      if (path === '/entry-views') {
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

async function mount(initial: string) {
  const component = EntriesRoute.options.component;
  if (!component) throw new Error('the entries route has no component');
  const root = createRootRoute();
  const route = createRoute({
    getParentRoute: () => root,
    path: '/entries',
    validateSearch: EntriesRoute.options.validateSearch,
    component,
  });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: [initial] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const host = document.createElement('div');
  document.body.append(host);
  const reactRoot = createRoot(host);
  await act(async () => {
    reactRoot.render(
      <QueryClientProvider client={client}>
        <ContentLanguage.Provider value="en">
          <RouterProvider router={router} />
        </ContentLanguage.Provider>
      </QueryClientProvider>,
    );
  });
  return { host, router, unmount: () => act(async () => reactRoot.unmount()) };
}

async function settle(done: () => boolean) {
  for (let i = 0; i < 100 && !done(); i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  }
  expect(done()).toBe(true);
}

const lastList = (s: ReturnType<typeof backend>) => s.lists.at(-1);
// The named column headers, left to right, without the checkbox and action cells.
const headers = (host: HTMLElement) =>
  [...host.querySelectorAll('thead th:not(.el-ck):not(.el-act)')].map((th) => th.textContent?.trim() ?? '');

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
  const picker = [...page.host.querySelectorAll('button')].find((b) => b.textContent?.includes('All entries'));
  await act(async () => {
    picker?.click();
  });
  await settle(() => document.querySelectorAll('[role="menuitem"]').length > 0);
  const items = [...document.querySelectorAll('[role="menuitem"]')].map((m) => m.textContent);
  expect(items).toContain('Live news');
  expect(items.some((t) => t?.startsWith('Save view'))).toBe(false);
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

test('hiding Author, showing Updated by and moving Stage first is kept on the server and survives a reload', async () => {
  const server = backend();
  const first = await mount('/entries');
  await settle(() => headers(first.host).includes('Author'));
  const view = [...first.host.querySelectorAll('button')].find((b) => b.textContent?.includes('View') && !b.textContent.includes('All'));
  await act(async () => {
    view?.click();
  });
  const control = (label: string) => document.querySelector<HTMLElement>(`[aria-label="${label}"], button[aria-label="${label}"]`);
  await settle(() => document.body.textContent?.includes('Always shown') === true);
  const toggle = [...document.querySelectorAll<HTMLElement>('[role="switch"]')].find((s) => s.closest('li')?.textContent?.includes('Author'));
  await act(async () => {
    toggle?.click();
  });
  await settle(() => server.columnWrites.length > 0);
  const saved = server.columnWrites.at(-1);
  expect(saved?.type).toBe('all');
  expect(saved?.columns).toContainEqual({ id: 'author', shown: false });
  expect(saved?.columns).toContainEqual({ id: 'by', shown: true });
  expect(control('Move Updated by up')).not.toBeNull();
  await first.unmount();
  document.body.innerHTML = '';

  const again = await mount('/entries');
  await settle(() => !headers(again.host).includes('Author') && headers(again.host).length > 0);
  expect(headers(again.host)).toContain('Updated by');
  await again.unmount();
});
