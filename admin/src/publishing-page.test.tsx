/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import { type DeployHook, type DeployRun, deployKeys } from './deploys';
import { routeTree } from './routeTree.gen';
import { siteZipKeys } from './sitezip';

// The real route tree mounts the shell, which opens the admin event stream.
// This one never connects, which is the "event stream down" case.
class SilentEventSource {
  addEventListener() {}
  close() {}
}
const realEventSource = globalThis.EventSource;
const realFetch = globalThis.fetch;
const mountedPages: { root: Root; queryClient: QueryClient }[] = [];

beforeEach(() => {
  Object.assign(globalThis, { EventSource: SilentEventSource });
});

afterEach(async () => {
  globalThis.fetch = realFetch;
  for (const page of mountedPages.splice(0).reverse()) {
    await act(async () => page.root.unmount());
    page.queryClient.clear();
  }
  Object.assign(globalThis, { EventSource: realEventSource });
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
    can_publish: true,
    capabilities: capabilitiesFor(role),
    edits_own_published: editsOwnPublished(role),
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
      return (
        handler(url, init) ??
        (url.pathname.endsWith('/site-zip') && init?.method !== 'POST'
          ? json({ status: 'none', site_url: 'https://site.example' })
          : new Response('{}', { status: 404 }))
      );
    },
    { preconnect: realFetch.preconnect },
  );
  return calls;
}

async function mount(role: Profile['role'], start: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(sessionQuery.queryKey, profile(role));
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [start] }),
    context: { queryClient },
    origin: 'http://admin.test',
  });
  const host = document.createElement('div');
  document.body.append(host);
  const reactRoot = createRoot(host);
  mountedPages.push({ root: reactRoot, queryClient });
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

// Polls inside act until the page shows what the test expects, so a slow CI
// run waits longer instead of asserting on a half-refreshed card.
async function waitFor(check: () => boolean, what: string, timeoutMs = 5000) {
  const deadline = Date.now() + timeoutMs;
  while (!check()) {
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`);
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 10));
    });
  }
}

async function settle(ms = 30) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

function button(host: HTMLElement, label: string): HTMLButtonElement | undefined {
  return [...host.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);
}

test('with the event stream down, polling that first sees a finished run refreshes the live card and hooks', async () => {
  let history = [run({ id: 1 })];
  let live = run({ id: 1, actor: { id: 'u1', name: 'Old Publisher' } });
  const hook: DeployHook = { name: 'rebuild', url: 'https://hooks.example/…abcd', enabled: true, runs: 'publish', last_run: null };
  let hookRun: DeployRun | null = null;
  const calls = fakeApi((url) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json(history);
    if (url.pathname.endsWith('/deploy-hooks')) return json([{ ...hook, last_run: hookRun }]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  expect(host.textContent).toContain('Old Publisher');

  const liveCalls = () => calls.filter((c) => c === 'GET /deploys/live').length;
  const before = liveCalls();

  live = run({ id: 2, actor: { id: 'u2', name: 'New Publisher' } });
  hookRun = run({ id: 3, kind: 'hook', hook_name: 'rebuild', http_status: 200 });
  history = [run({ id: 2, actor: { id: 'u2', name: 'New Publisher' } }), run({ id: 1 })];
  await act(async () => {
    await queryClient.refetchQueries({ queryKey: deployKeys.history(1) });
  });
  const liveCard = () => [...host.querySelectorAll('section, div')].find((el) => el.textContent?.startsWith('Live site'));
  await waitFor(
    () => liveCard()?.textContent?.includes('New Publisher') === true && host.textContent?.includes('HTTP 200') === true,
    'the live card and hooks to show the new run',
  );

  expect(liveCalls()).toBeGreaterThan(before);
  expect(liveCard()?.textContent).toContain('New Publisher');
  expect(host.textContent).toContain('HTTP 200');
});

test('Run again from history page 2 goes to page 1', async () => {
  const rows = Array.from({ length: 21 }, (_, i) => run({ id: 100 - i, summary: `Published ${i}` }));
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live: rows[0], latest_failed: null });
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    if (init?.method === 'POST' && url.pathname.endsWith('/retry')) return new Response('Accepted', { status: 202 });
    if (url.pathname.endsWith('/deploys')) return json(rows.slice(Number(url.searchParams.get('offset'))));
    return undefined;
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
    return undefined;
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

test('an editor following /cache lands on Publishing with the history but no hooks, CDN or Run again', async () => {
  const cleared = run({ id: 7, kind: 'cache_purge', summary: 'Purged 2 addresses: /about, /team', actor: { id: 'u2', name: 'Ed Editor' } });
  const calls = fakeApi((url) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 6 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([cleared, run({ id: 6 })]);
    return undefined;
  });
  const { host, router } = await mount('editor', '/cache');
  expect(router.state.location.pathname).toBe('/publishing');
  expect(button(host, 'Republish site')).toBeDefined();
  expect(button(host, 'Clear addresses')).toBeDefined();
  const text = host.textContent ?? '';
  expect(text).toContain('Live site');
  expect(text).toContain('Purged 2 addresses: /about, /team');
  expect(text).toContain('Ed Editor');
  expect(text).not.toContain('Deploy hooks');
  expect(text).not.toContain('CDN purging');
  expect(button(host, 'Run again')).toBeUndefined();
  expect(button(host, 'Clear everything')).toBeUndefined();
  expect(calls.filter((c) => /\/(deploy-hooks|cache)\b/.test(c))).toEqual([]);
});

test('the live card shows the Cloudflare Pages address, upload time and failure', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/deploys/live')) {
      return json({
        live: run({ id: 1 }),
        latest_failed: null,
        cloudflare_pages: {
          project: 'site-one',
          url: 'https://site-one.pages.dev',
          uploaded_at: '2026-12-17T10:00:04Z',
          failure: 'The Cloudflare Pages project does not exist; create it with `wrangler pages project create`.',
        },
      });
    }
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');

  expect(host.textContent).toContain('Cloudflare Pages');
  expect(host.textContent).toContain('Last upload');
  expect(host.textContent).toContain('The Cloudflare Pages project does not exist; create it with `wrangler pages project create`.');
  expect(host.querySelector('a[href="https://site-one.pages.dev"]')).not.toBeNull();
});

test('the Cloudflare Pages address is a link only for https', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/deploys/live')) {
      return json({
        live: run({ id: 1 }),
        latest_failed: null,
        cloudflare_pages: { project: 'site-one', url: 'http://site-one.pages.dev', uploaded_at: null, failure: '' },
      });
    }
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');

  expect(host.textContent).toContain('http://site-one.pages.dev');
  expect(host.querySelector('a[href="http://site-one.pages.dev"]')).toBeNull();
});

type SiteZipState = {
  status: string;
  site_url: string;
  missing?: string[];
  files?: number;
  size_bytes?: number;
  created_at?: string;
  pages_done?: number;
  pages_total?: number;
  failure_reason?: string;
  failed_page?: string;
};

function siteZip(over: Partial<SiteZipState>): SiteZipState {
  return { status: 'none', site_url: 'https://site.example', ...over };
}

function publishingApi(zipState: SiteZipState, onCreate?: () => void) {
  return fakeApi((url, init) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    if (url.pathname.endsWith('/site-zip') && init?.method === 'POST') {
      onCreate?.();
      return json({ ...zipState, status: 'running' }, 202);
    }
    if (url.pathname.endsWith('/site-zip')) return json(zipState);
    if (url.pathname.endsWith('/session/proof')) return new Response(null, { status: 204 });
    return undefined;
  });
}

test.each([
  {
    name: 'nothing made',
    state: siteZip({ status: 'none' }),
    wants: ['Host it yourself', 'Made for', 'site.example', 'Create files'],
    missing: ['Download', 'Building the pages'],
  },
  {
    name: 'a file whose address was not recorded',
    state: siteZip({ status: 'ready', site_url: '', files: 61, size_bytes: 12345, created_at: new Date().toISOString() }),
    wants: ['site.zip', 'Download'],
    missing: ['Made for'],
  },
  {
    name: 'building',
    state: siteZip({ status: 'running', pages_done: 38, pages_total: 61 }),
    wants: ['Building the pages', '38 of 61'],
    missing: ['Create files', 'Download'],
  },
  {
    name: 'building with the last file',
    state: siteZip({ status: 'running', pages_done: 38, pages_total: 61, files: 60, size_bytes: 12345, created_at: new Date().toISOString() }),
    wants: ['Building the pages', '38 of 61', 'site.zip', '60 files', 'Download'],
    missing: ['Create files', 'Create again'],
  },
  {
    name: 'ready',
    state: siteZip({ status: 'ready', files: 61, size_bytes: 12345, created_at: new Date().toISOString() }),
    wants: ['site.zip', '61 files', 'made just now', 'Download', 'Create again', 'Unpack the ZIP file.', 'The files don’t change after an edit in Sill.'],
    missing: ['Create files', 'Building the pages'],
  },
  {
    name: 'failed with the last file',
    state: siteZip({
      status: 'failed',
      files: 61,
      size_bytes: 12345,
      created_at: new Date().toISOString(),
      failure_reason: 'The site build failed.',
      failed_page: '/broken/',
    }),
    wants: ['The site build failed.', '/broken/', 'site.zip', 'Download', 'Create again'],
    missing: ['Building the pages'],
  },
  {
    name: 'not possible on this server',
    state: siteZip({ status: 'unavailable', missing: ['web_dir', 'output_dir'] }),
    wants: ['cannot build static files', 'web directory', 'static output directory'],
    missing: ['Create files', 'Download'],
  },
  {
    name: 'not possible with the last file',
    state: siteZip({ status: 'unavailable', missing: ['web_dir'], files: 61, size_bytes: 12345, created_at: new Date().toISOString() }),
    wants: ['cannot build static files', 'web directory', 'site.zip', 'Download'],
    missing: ['Create files', 'Create again'],
  },
])('the Host it yourself card renders $name', async ({ state, wants, missing }) => {
  publishingApi(state);
  const { host } = await mount('administrator', '/publishing');
  const text = host.textContent ?? '';
  for (const want of wants) expect(text).toContain(want);
  for (const unwanted of missing) expect(text).not.toContain(unwanted);
});

test('Create files posts and shows the building state the API returns', async () => {
  let posts = 0;
  publishingApi(siteZip({ status: 'none' }), () => {
    posts++;
  });
  const { host } = await mount('administrator', '/publishing');
  const create = button(host, 'Create files');
  if (!create) throw new Error('no Create files button');
  await act(async () => {
    create.click();
  });
  await waitFor(() => (host.textContent ?? '').includes('Building the pages'), 'the building state');
  expect(posts).toBe(1);
});

test('a status answer asked for before Create files does not replace the building state', async () => {
  let asked = 0;
  let release: (() => void) | undefined;
  const old = siteZip({ status: 'none' });
  publishingApi(old);
  const answer = globalThis.fetch;
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input).endsWith('/site-zip') && init?.method !== 'POST' && ++asked === 2) {
        await new Promise<void>((resolve) => {
          release = resolve;
        });
        return json(old);
      }
      return answer(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const { host, queryClient } = await mount('administrator', '/publishing');
  await act(async () => {
    void queryClient.refetchQueries({ queryKey: siteZipKeys.status() });
  });
  await waitFor(() => release !== undefined, 'the held status request');
  await act(async () => {
    button(host, 'Create files')?.click();
  });
  await waitFor(() => (host.textContent ?? '').includes('Building the pages'), 'the building state');
  await act(async () => {
    release?.();
  });
  await settle();
  expect(host.textContent).toContain('Building the pages');
  // The card polls only while it shows a running creation.
  await waitFor(() => asked > 2, 'the next status request');
});

test('Download proves this session before following the ZIP link', async () => {
  const calls = publishingApi(siteZip({ status: 'ready', files: 61, created_at: new Date().toISOString() }));
  const went: string[] = [];
  const realAssign = window.location.assign;
  Object.defineProperty(window.location, 'assign', { configurable: true, value: (to: string) => went.push(to) });
  try {
    const { host } = await mount('administrator', '/publishing');
    const link = host.querySelector<HTMLAnchorElement>('a[download]');
    if (!link) throw new Error('no ZIP download link');
    await act(async () => {
      link.click();
    });
    await waitFor(() => went.length === 1, 'the download navigation');
    expect(calls).toContain('GET /session/proof');
    expect(went).toEqual(['/api/v1/admin/site-zip/download']);
  } finally {
    Object.defineProperty(window.location, 'assign', { configurable: true, value: realAssign });
  }
});
