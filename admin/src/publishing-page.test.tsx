/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  createMemoryHistory,
  createRootRouteWithContext,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import { type DeployHook, type DeployRun, deployKeys } from './deploys';
import { Route as CacheRoute } from './routes/_app/cache';
import { Route as PublishingRoute } from './routes/_app/publishing';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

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
  };
}

function run(over: Partial<DeployRun> = {}): DeployRun {
  return {
    id: 1,
    kind: 'publish',
    status: 'succeeded',
    actor: { id: 'u1', name: 'Old Publisher' },
    summary: 'Published About',
    started_at: '2026-12-17T10:00:00Z',
    finished_at: '2026-12-17T10:00:04Z',
    duration_ms: 4000,
    pages_total: 12,
    pages_done: 12,
    failed_page: '',
    failure_reason: '',
    hook_name: '',
    http_status: null,
    ...over,
  };
}

const json = (data: unknown, status = 200) =>
  new Response(JSON.stringify({ data }), { status, headers: { 'Content-Type': 'application/json' } });

type Handler = (url: URL, init: RequestInit | undefined) => Response | undefined;

function fakeApi(handler: Handler) {
  const calls: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://admin.test');
      calls.push(`${init?.method ?? 'GET'} ${url.pathname.replace('/api/v1/admin', '')}${url.search}`);
      return handler(url, init) ?? new Response('{}', { status: 404 });
    },
    { preconnect: realFetch.preconnect },
  );
  return calls;
}

async function mount(role: Profile['role'], start: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(sessionQuery.queryKey, profile(role));
  const root = createRootRouteWithContext<{ queryClient: QueryClient }>()();
  const app = createRoute({ getParentRoute: () => root, id: '_app' });
  const cache = createRoute({
    getParentRoute: () => app,
    path: 'cache',
    beforeLoad: CacheRoute.options.beforeLoad,
  });
  const publishing = createRoute({
    getParentRoute: () => app,
    path: 'publishing',
    validateSearch: PublishingRoute.options.validateSearch,
    loaderDeps: PublishingRoute.options.loaderDeps,
    loader: PublishingRoute.options.loader,
    component: PublishingRoute.options.component,
  });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([cache, publishing])]),
    history: createMemoryHistory({ initialEntries: [start] }),
    context: { queryClient },
    origin: 'http://admin.test',
  });
  const host = document.createElement('div');
  document.body.append(host);
  const reactRoot = createRoot(host);
  await act(async () => {
    await router.load();
    reactRoot.render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  await settle();
  return { host, router, queryClient };
}

async function settle(ms = 30) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

function button(host: HTMLElement, label: string): HTMLButtonElement | undefined {
  return [...host.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);
}

test('with the event stream down, polling that sees a run finish also refreshes the live card and hooks', async () => {
  let history = [run({ id: 1 })];
  let live = run({ id: 1, actor: { id: 'u1', name: 'Old Publisher' } });
  const hook: DeployHook = { name: 'rebuild', url: 'https://hooks.example/…abcd', enabled: true, runs: 'publish', last_run: null };
  let hookRun: DeployRun | null = null;
  const calls = fakeApi((url) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json(history);
    if (url.pathname.endsWith('/deploy-hooks')) return json([{ ...hook, last_run: hookRun }]);
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  expect(host.textContent).toContain('Old Publisher');

  history = [run({ id: 2, status: 'running', finished_at: null, duration_ms: null }), run({ id: 1 })];
  await act(async () => {
    await queryClient.refetchQueries({ queryKey: deployKeys.history(1) });
  });
  await settle();
  expect(host.textContent).toContain('A run is in progress.');
  const liveCalls = () => calls.filter((c) => c === 'GET /deploys/live').length;
  const before = liveCalls();

  live = run({ id: 2, actor: { id: 'u2', name: 'New Publisher' } });
  hookRun = run({ id: 3, kind: 'hook', hook_name: 'rebuild', http_status: 200 });
  history = [run({ id: 2, actor: { id: 'u2', name: 'New Publisher' } }), run({ id: 1 })];
  await act(async () => {
    await queryClient.refetchQueries({ queryKey: deployKeys.history(1) });
  });
  await settle();

  expect(liveCalls()).toBeGreaterThan(before);
  const liveCard = [...host.querySelectorAll('section, div')].find((el) => el.textContent?.startsWith('Live site'));
  expect(liveCard?.textContent).toContain('New Publisher');
  expect(host.textContent).toContain('HTTP 200');
});

test('Run again from history page 2 goes to page 1', async () => {
  const rows = Array.from({ length: 21 }, (_, i) => run({ id: 100 - i, summary: `Published ${i}` }));
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live: rows[0], latest_failed: null });
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    if (init?.method === 'POST' && url.pathname.endsWith('/retry')) return new Response('Accepted', { status: 202 });
    if (url.pathname.endsWith('/deploys')) return json(rows.slice(Number(url.searchParams.get('offset'))));
  });
  const { host, router } = await mount('administrator', '/publishing?page=2');
  expect(router.state.location.search).toEqual({ page: 2 });
  const again = button(host, 'Run again');
  if (!again) throw new Error('no Run again button');
  await act(async () => {
    again.click();
  });
  await settle();
  expect(router.state.location.search).toEqual({ page: 1 });
});

test('a failed cache status load shows an error with Try again on the CDN card', async () => {
  let failing = true;
  const calls = fakeApi((url) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/cache')) {
      return failing
        ? new Response('{"detail":"down"}', { status: 500, headers: { 'Content-Type': 'application/problem+json' } })
        : json({ last_cleared_at: null, last_cleared_by: null, cdn: { configured: false, enabled: false, last_purge: null } });
    }
  });
  const { host } = await mount('administrator', '/publishing');
  expect(host.textContent).toContain('CDN purging');
  expect(host.textContent).toContain('Could not load the CDN status');
  failing = false;
  const retry = button(host, 'Try again');
  if (!retry) throw new Error('no Try again button');
  await act(async () => {
    retry.click();
  });
  await settle();
  expect(host.textContent).not.toContain('Could not load the CDN status');
  expect(host.textContent).toContain('Not configured');
  expect(calls.filter((c) => c === 'GET /cache').length).toBe(2);
});

test('an editor following /cache lands on Publishing with republish and addresses only', async () => {
  const calls = fakeApi(() => undefined);
  const { host, router } = await mount('editor', '/cache');
  expect(router.state.location.pathname).toBe('/publishing');
  expect(button(host, 'Republish site')).toBeDefined();
  expect(button(host, 'Clear addresses')).toBeDefined();
  expect(host.querySelector('textarea')).not.toBeNull();
  const text = host.textContent ?? '';
  expect(text).not.toContain('History');
  expect(text).not.toContain('Deploy hooks');
  expect(text).not.toContain('CDN purging');
  expect(button(host, 'Clear everything')).toBeUndefined();
  expect(calls).toEqual([]);
});
