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
import { publishStateKeys } from './publish-state-query';
import { homeKeys } from './home';
import { PAGES_PROJECT_MISSING } from './publishing-host';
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
const realScrollIntoView = Element.prototype.scrollIntoView;
const mountedPages: { root: Root; queryClient: QueryClient }[] = [];

beforeEach(() => {
  Object.assign(globalThis, { EventSource: SilentEventSource });
});

afterEach(async () => {
  globalThis.fetch = realFetch;
  Element.prototype.scrollIntoView = realScrollIntoView;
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
    upload_skipped: false,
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

function hostConnection(over: Record<string, unknown> = {}) {
  return {
    id: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001',
    kind: 'cloudflare',
    label: 'Cloudflare Pages',
    key: 'saved',
    version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001',
    account_id: 'account-1',
    project: 'site-two',
    project_id: 'p2',
    address: 'https://site-two.pages.dev',
    team_id: '',
    auto_publish: false,
    enabled: true,
    restored: false,
    first_publish_done: true,
    last_published_at: '2026-12-17T10:00:04Z',
    last_failed_at: null,
    last_failure_reason: '',
    created_at: '2026-12-17T09:00:00Z',
    updated_at: '2026-12-17T09:00:00Z',
    ...over,
  };
}

const json = (data: unknown, status = 200) =>
  new Response(JSON.stringify({ data }), { status, headers: { 'Content-Type': 'application/json' } });

test('the host chooser offers Netlify with its account-wide key warning', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys') || url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  expect(button(host, 'Connect Netlify')).toBeDefined();
  expect(host.textContent).toContain("Serves the site from Netlify's network. The key reaches every Netlify team you belong to, except teams that require single sign-on and that you did not allow.");
});

type Handler = (url: URL, init: RequestInit | undefined) => Response | Promise<Response> | undefined;

function fakeApi(handler: Handler) {
  const calls: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://admin.test');
      calls.push(`${init?.method ?? 'GET'} ${url.pathname.replace('/api/v1/admin', '')}${url.search}`);
      const given = handler(url, init);
      if (given) return given;
      if (url.pathname.endsWith('/integrations/publishing')) {
        return json({ upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null });
      }
      if (url.pathname.endsWith('/site-zip') && init?.method !== 'POST') {
        return json({ status: 'none', site_url: 'https://site.example' });
      }
      return new Response('{}', { status: 404 });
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

function cardByTitle(host: HTMLElement, title: string): HTMLElement | undefined {
  return [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.querySelector('h2')?.textContent === title);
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

test('with the event stream down, a finished publish refreshes the host connection', async () => {
  const running = run({ id: 1, kind: 'republish', status: 'running', finished_at: null, duration_ms: null });
  let history = [running];
  let connection = hostConnection({ auto_publish: false, first_publish_done: false, last_published_at: null });
  const calls = fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json(history);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  await waitFor(() => host.querySelector('[role="switch"]') !== null, 'the automatic publishing switch');
  const statusCalls = () => calls.filter((c) => c === 'GET /integrations/publishing').length;
  const before = statusCalls();

  history = [run({ id: 1, kind: 'republish' })];
  connection = hostConnection({ auto_publish: true, first_publish_done: true, last_published_at: '2026-12-17T10:00:04Z' });
  await act(async () => {
    await queryClient.refetchQueries({ queryKey: deployKeys.history(1) });
  });
  await waitFor(() => host.querySelector('[role="switch"]')?.getAttribute('aria-checked') === 'true', 'the refreshed automatic publishing switch');

  expect(statusCalls()).toBeGreaterThan(before);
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

for (const [label, path] of [['Republish site', '/deploys'], ['Run again', '/retry']] as const) {
  test(`${label} asks for the top bar's publish status again`, async () => {
    fakeApi((url, init) => {
      if (init?.method === 'POST' && url.pathname.endsWith(path)) return new Response('Accepted', { status: 202 });
      if (url.pathname.endsWith('/deploys/live')) return json({ live: run(), latest_failed: null });
      if (url.pathname.endsWith('/deploy-hooks')) return json([]);
      if (url.pathname.endsWith('/deploys')) return json([run()]);
      return undefined;
    });
    const { host, queryClient } = await mount('administrator', '/publishing');
    queryClient.setQueryData(publishStateKeys.all, {});
    await act(async () => button(host, label)?.click());
    await settle();
    expect(queryClient.getQueryState(publishStateKeys.all)?.isInvalidated).toBe(true);
  });
}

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
          failure: 'The Cloudflare Pages project does not exist; create it with `wrangler pages project create`, then connect it again if it was connected in the admin.',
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
  expect(host.textContent).toContain('The Cloudflare Pages project does not exist; create it with `wrangler pages project create`, then connect it again if it was connected in the admin.');
  expect(host.querySelector('a[href="https://site-one.pages.dev"]')).not.toBeNull();
});

const fixedFailureReasons = [
  'The site build failed.',
  'The site build took longer than the build timeout.',
  'The deploy hook failed.',
  'The deploy hook was turned off before it ran.',
  'The CDN purge failed.',
  'The site is too large for Cloudflare Pages.',
  'The Cloudflare Pages upload is not signed in.',
  'Cloudflare refused the API token; check the token, its Cloudflare Pages permission and the account ID.',
  'The Cloudflare Pages project does not exist; create it with `wrangler pages project create`, then connect it again if it was connected in the admin.',
  'The Cloudflare Pages upload took longer than the upload timeout.',
  'The Cloudflare Pages upload failed; the server log has the details.',
  'The deploy failed; the server log has the details.',
];

for (const [index, reason] of fixedFailureReasons.entries()) {
  test(`the live card punctuates fixed failure reason ${index + 1} once`, async () => {
    fakeApi((url) => {
      if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: run({ id: 2, status: 'failed', failure_reason: reason }) });
      if (url.pathname.endsWith('/deploys')) return json([run({ id: 2, status: 'failed' }), run({ id: 1 })]);
      if (url.pathname.endsWith('/deploy-hooks')) return json([]);
      return undefined;
    });
    const { host } = await mount('administrator', '/publishing');
    await waitFor(() => host.textContent?.includes('Last publish failed') === true, 'the failed live state');

    const liveCard = cardByTitle(host, 'Live site');
    expect(liveCard?.textContent).toContain(reason);
    expect(liveCard?.textContent).not.toContain(`${reason}.`);
  });
}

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


test('with nothing connected, the host card offers Cloudflare Pages and Netlify', async () => {
  const calls = fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Connect a host') === true, 'the empty host card');

  expect(host.textContent).toContain('Sill builds the pages and uploads them to the host. Visitors keep reading them there, even while this server is off.');
  expect(host.textContent).toContain('Cloudflare Pages');
  expect(button(host, 'Connect Cloudflare Pages')).toBeDefined();
  expect(button(host, 'Republish site')).toBeDefined();
  expect(button(host, 'Connect Netlify')).toBeDefined();
  expect(host.textContent).not.toContain('Vercel');
  expect(host.textContent).not.toContain('GitHub Pages');
  expect(host.textContent?.toLowerCase()).not.toContain('coming soon');
  expect(calls).toContain('GET /integrations/publishing');
});

test('the main action is Publish now while an enabled host connection can publish', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ first_publish_done: false, last_published_at: null }) });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Not published yet') === true, 'the connected card');

  expect(button(host, 'Publish now')).toBeDefined();
  expect(button(host, 'Republish site')).toBeUndefined();
});


test('a server that cannot upload does not offer a host connection', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ connected: false, environment: null, connection: null, upload_available: false, upload_unavailable_reason: 'publisher_off' });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Connect a host') === true, 'the empty host card');

  expect(host.textContent).toContain("This server isn't set up to upload the site. Add static and pages to PUBLISHERS in the server configuration, then restart Sill.");
  expect(button(host, 'Connect Cloudflare Pages')).toBeUndefined();
});

test('a site not published as static files links to the render mode setting instead of offering a connection', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ connected: false, environment: null, connection: null, upload_available: false, upload_unavailable_reason: 'render_mode' });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Connect a host') === true, 'the empty host card');

  expect(host.textContent).toContain("The site isn't published as static files. Change Render mode in Settings.");
  const link = host.querySelector('a[href="/settings/publishing"]');
  expect(link?.textContent).toBe('Render mode');
  expect(button(host, 'Connect Cloudflare Pages')).toBeUndefined();
});

test('after a switch away from static files, the card says the copy at the host stays online once something was published', async () => {
  for (const published of ['2026-12-29T10:00:00Z', null]) {
    fakeApi((url) => {
      if (url.pathname.endsWith('/integrations/publishing')) {
        return json({ connected: true, environment: null, connection: hostConnection({ last_published_at: published }), upload_available: false, upload_unavailable_reason: 'render_mode' });
      }
      if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
      if (url.pathname.endsWith('/deploys')) return json([]);
      if (url.pathname.endsWith('/deploy-hooks')) return json([]);
      return undefined;
    });
    const { host } = await mount('administrator', '/publishing');
    await waitFor(() => host.textContent?.includes("The site isn't published as static files.") === true, 'the render mode notice');
    const notice = 'The copy at Cloudflare Pages stays online as last uploaded; remove or replace it at Cloudflare Pages.';
    expect(host.textContent?.includes(notice)).toBe(published !== null);
  }
});

test('an existing connection stays visible without Publish now while uploads cannot run', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ connected: true, environment: null, connection: hostConnection(), upload_available: false, upload_unavailable_reason: 'publisher_off' });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Saved and hidden') === true, 'the connected card');

  expect(host.textContent).toContain("This server isn't set up to upload the site. Add static and pages to PUBLISHERS in the server configuration, then restart Sill.");
  expect(button(host, 'Replace key')).toBeDefined();
  expect(button(host, 'Disconnect')).toBeDefined();
  expect(button(host, 'Republish site')).toBeDefined();
  expect(button(host, 'Publish now')).toBeUndefined();
});


async function fill(field: HTMLInputElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(field, value);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

function dialog(): HTMLElement {
  const found = document.querySelector<HTMLElement>('[role="dialog"], [role="alertdialog"]');
  if (!found) throw new Error('no dialog');
  return found;
}

test('a refused key shows the API field message beside the key and keeps it only in the open dialog', async () => {
  const sent: unknown[] = [];
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      sent.push(JSON.parse(String(init?.body)));
      return Response.json(
        { detail: 'validation failed', errors: [{ field: 'key', message: 'the host refused the API key' }] },
        { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Connect Cloudflare Pages') !== undefined, 'the connect button');
  await act(async () => button(host, 'Connect Cloudflare Pages')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the connect dialog');

  expect(dialog().textContent).toContain('Create a key at Cloudflare');
  expect(dialog().textContent).toContain('Choose Create Token, then Create Custom Token.');
  expect(dialog().textContent).toContain('Create a Direct Upload project at Cloudflare first. Such a project cannot be switched to Git later.');
  expect(dialog().querySelector<HTMLAnchorElement>('a[href="https://dash.cloudflare.com/profile/api-tokens"]')?.textContent).toBe('Open API tokens at Cloudflare');
  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  const account = dialog().querySelector<HTMLInputElement>('input[name="account_id"]');
  if (!key || !account) throw new Error('missing key or account field');
  expect(key.type).toBe('password');
  expect(key.autocomplete).toBe('new-password');
  await fill(key, 'cf-secret-key');
  await fill(account, 'account-1');
  await act(async () => {
    [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Check key')?.click();
  });
  await waitFor(() => dialog().textContent?.includes('the host refused the API key') === true, 'the refused-key message');

  expect(sent).toEqual([{ kind: 'cloudflare', key: 'cf-secret-key', account_id: 'account-1' }]);
  expect(key.closest('.ui-field')?.textContent).toContain('the host refused the API key');
  expect(key.getAttribute('aria-invalid')).toBe('true');
  expect(key.value).toBe('cf-secret-key');
  expect(dialog().textContent).not.toContain('Choose the project');
});


async function openConnectDialog(host: HTMLElement) {
  await waitFor(() => button(host, 'Connect Cloudflare Pages') !== undefined, 'the connect button');
  await act(async () => button(host, 'Connect Cloudflare Pages')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the connect dialog');
}

async function pasteKey(keyText = 'cf-secret-key', account = 'account-1') {
  await fillKey(keyText, account);
  await act(async () => pressCheckKey());
}

function pressCheckKey() {
  const check = [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Check key');
  check?.focus();
  check?.click();
}

async function fillKey(keyText = 'cf-secret-key', account = 'account-1') {
  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  const accountField = dialog().querySelector<HTMLInputElement>('input[name="account_id"]');
  if (!key || !accountField) throw new Error('missing key or account field');
  await fill(key, keyText);
  await fill(accountField, account);
}

test('an accepted key lists the projects and moves focus to the project choice', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return json({
        ok: true,
        projects: [
          { id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' },
          { id: 'p2', name: 'site-two', address: 'https://site-two.pages.dev', production_branch: 'main' },
        ],
      });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey();
  await waitFor(() => dialog().textContent?.includes('Choose the project') === true, 'the project step');

  const trigger = projectTrigger();
  expect(trigger.textContent).toContain('Choose a project');
  expect(document.activeElement).toBe(trigger);
  const labelId = trigger.getAttribute('aria-labelledby');
  expect(labelId && document.getElementById(labelId)?.textContent).toBe('Project');
  await openProjectPicker();
  expect(projectOptions().map((option) => option.textContent?.trim())).toEqual(['site-onesite-one.pages.dev', 'site-twosite-two.pages.dev']);
  await act(async () => projectOptions()[1]?.click());
  await settle();
  expect(dialog().textContent).toContain('Cloudflare accepted the key. Choose the project.');
  expect(dialog().textContent).toContain("Publishing replaces what is online at site-two.pages.dev now, and at the project's other addresses.");
  expect(dialog().textContent).not.toContain('New project');
  expect(dialog().textContent).not.toContain('Create a new project');
  expect(dialog().querySelector('[role="status"]')?.textContent).toContain('Cloudflare accepted the key.');
});


test('the project choice has the focus as soon as Check key is gone, so the dialog does not take it', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      const answer = json({ ok: true, projects: [{ id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' }] });
      return new Promise((done) => setTimeout(() => done(answer), 20));
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await fillKey();

  // The dialog looks for lost focus in a microtask after the removal, as this does.
  // The real order needs a late answer and no act: both would run every effect before that.
  let focusedAfterRemoval: Element | null | undefined;
  const removeChild = Node.prototype.removeChild;
  Node.prototype.removeChild = function <T extends Node>(this: Node, child: T): T {
    if (child.contains(document.activeElement) && document.activeElement?.textContent !== '') {
      queueMicrotask(() => {
        focusedAfterRemoval = document.activeElement;
      });
    }
    removeChild.call(this, child);
    return child;
  };
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: false });
  try {
    pressCheckKey();
    for (let n = 0; n < 200 && focusedAfterRemoval === undefined; n++) await new Promise((done) => setTimeout(done, 5));
  } finally {
    Node.prototype.removeChild = removeChild;
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  }
  expect(focusedAfterRemoval?.getAttribute('role')).toBe('combobox');
});

function projectField(): HTMLElement {
  const field = [...dialog().querySelectorAll<HTMLElement>('.ui-field')].find((f) => ['Project', 'Site'].includes(f.querySelector('.ui-label')?.textContent ?? ''));
  if (!field) throw new Error('no Project field');
  return field;
}

function projectTrigger(): HTMLElement {
  const trigger = projectField().querySelector<HTMLElement>('[role="combobox"]');
  if (!trigger) throw new Error('no project picker');
  return trigger;
}

const projectPickerOpen = () => dialog().querySelector('[role="combobox"]') !== null;

async function openProjectPicker() {
  await act(async () => projectTrigger().click());
  await settle();
}

function projectOptions(): HTMLElement[] {
  return [...document.querySelectorAll<HTMLElement>('[role="option"]')];
}

async function chooseProject(name: string) {
  await openProjectPicker();
  const option = projectOptions().find((o) => o.textContent?.trim().startsWith(name));
  if (!option) throw new Error(`no project option ${name}`);
  await act(async () => option.click());
  await settle();
}

test('connect stores the checked key with the chosen project and closes the dialog', async () => {
  let status: unknown = { connected: false, environment: null, connection: null };
  const puts: unknown[] = [];
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return json({
        ok: true,
        projects: [
          { id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' },
          { id: 'p2', name: 'site-two', address: 'https://site-two.pages.dev', production_branch: 'main' },
        ],
      });
    }
    if (url.pathname.endsWith('/integrations/publishing/connection') && init?.method === 'PUT') {
      const body = JSON.parse(String(init.body));
      puts.push(body);
      const connection = hostConnection({ project: body.project, project_id: body.project === 'site-two' ? 'p2' : 'p1' });
      status = { upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection };
      return json(connection);
    }
    if (url.pathname.endsWith('/integrations/publishing') && (!init || !init.method || init.method === 'GET')) return json(status);
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey();
  await waitFor(projectPickerOpen, 'the project picker');
  await chooseProject('site-two');
  const connectButton = [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Connect');
  if (!connectButton) throw new Error('no Connect button');
  expect(connectButton.disabled).toBe(false);
  await act(async () => connectButton.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the dialog to close');

  expect(puts).toEqual([{ kind: 'cloudflare', key: 'cf-secret-key', account_id: 'account-1', project: 'site-two' }]);
  await waitFor(() => host.textContent?.includes('site-two') === true, 'the connected project');
  expect(document.querySelector('input[name="key"]')).toBeNull();
});

test('a key refused when the project is chosen is shown at the key, scrolled to and focused', async () => {
  const scrolled: Element[] = [];
  Element.prototype.scrollIntoView = function scrollIntoView(this: Element) {
    scrolled.push(this);
  };
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return json({ ok: true, projects: [{ id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' }] });
    }
    if (url.pathname.endsWith('/integrations/publishing/connection') && init?.method === 'PUT') {
      return Response.json(
        { detail: 'validation failed', errors: [{ field: 'key', message: "the key can read the project but can't publish to it; it needs the permission Account, Cloudflare Pages, Edit" }] },
        { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey();
  await waitFor(projectPickerOpen, 'the project picker');
  await chooseProject('site-one');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Connect')?.click());
  await waitFor(() => dialog().textContent?.includes("the key can read the project but can't publish to it; it needs the permission Account, Cloudflare Pages, Edit") === true, 'the refused project key message');

  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  if (!key) throw new Error('missing key field');
  expect(document.querySelector('[role="dialog"]')).not.toBeNull();
  expect(key.closest('.ui-field')?.textContent).toContain("the key can read the project but can't publish to it; it needs the permission Account, Cloudflare Pages, Edit");
  expect(document.activeElement).toBe(key);
  expect(scrolled).toContain(key);
});


test('a publish failure for a replaced project tells the administrator to connect again', async () => {
  const reason = 'The Cloudflare Pages project was replaced and has to be connected again.';
  const text = 'The project at Cloudflare is not the one that was connected. Disconnect, then connect again.';
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ last_failed_at: '2026-12-17T10:02:00Z', last_failure_reason: reason }) });
    }
    if (url.pathname.endsWith('/deploys/live')) {
      return json({ live: run({ id: 1 }), latest_failed: run({ id: 2, status: 'failed', failure_reason: reason }) });
    }
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 2, status: 'failed' }), run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes(text) === true, 'the replaced-project failure');

  const card = cardByTitle(host, 'Cloudflare Pages');
  expect(card?.textContent).toContain('Last publish failed');
  expect(card?.querySelector('[role="status"]')?.textContent).toContain(text);
});

test('a new connection shows its details and explains why automatic publishing is not available yet', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({
        connected: true,
        environment: null,
        connection: hostConnection({ first_publish_done: false, last_published_at: null, last_failed_at: null, last_failure_reason: '' }),
      });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Saved and hidden') === true, 'the connected card');

  expect(host.textContent).toContain('Not published yet');
  expect(host.textContent).toContain('Connected');
  expect(host.textContent).toContain('site-two');
  expect(host.querySelector('a[href="https://site-two.pages.dev"]')).not.toBeNull();
  expect(host.textContent).toContain('Saved and hidden');
  expect(host.textContent).toContain('Publish changes automatically');
  expect(host.textContent).toContain('Automatic publishing turns on after the first successful publish started by hand.');
  const toggle = host.querySelector<HTMLElement>('[role="switch"]');
  expect(toggle?.getAttribute('aria-disabled') === 'true' || toggle?.hasAttribute('disabled')).toBe(true);
  expect(button(host, 'Replace key')).toBeDefined();
  expect(button(host, 'Disconnect')).toBeDefined();
});


test('a server refusal of automatic publishing is shown on the card without a toast', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection() });
    if (url.pathname.endsWith('/integrations/publishing/connection/settings')) {
      return Response.json(
        { detail: 'validation failed', errors: [{ field: 'auto_publish', message: 'automatic publishing needs a successful manual publish first' }] },
        { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.querySelector('[role="switch"]') !== null, 'the automatic publishing switch');
  const toggle = host.querySelector<HTMLElement>('[role="switch"]');
  if (!toggle) throw new Error('no switch');
  await act(async () => toggle.click());
  await waitFor(() => host.textContent?.includes('automatic publishing needs a successful manual publish first') === true, 'the automatic publishing refusal');

  const card = [...host.querySelectorAll('.pg-card')].find((el) => el.textContent?.includes('Publish changes automatically'));
  expect(card?.textContent).toContain('automatic publishing needs a successful manual publish first');
  expect(document.body.textContent).not.toContain('Update Cloudflare Pages');
});

test('a running publish is announced on the host card', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection() });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 2, kind: 'republish', status: 'running', finished_at: null, duration_ms: null, pages_total: 61, pages_done: 38 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Uploading the files') === true, 'the publishing state');

  expect(host.textContent).toContain('Publishing');
  expect(host.textContent).toContain('Visitors keep seeing the last version until the new one is ready. You can leave this page.');
  expect(host.querySelector('[role="progressbar"][aria-label="Publish progress"]')).not.toBeNull();
  expect(host.querySelector('[role="status"]')?.textContent).toContain('Uploading the files');
  const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes('Cloudflare Pages'));
  if (!card) throw new Error('no Cloudflare Pages card');
  expect(card?.textContent).not.toContain('38 of 61 pages');
});

test('a finished publish is announced live on the host card', async () => {
  let live: DeployRun | null = null;
  let connection = hostConnection({ first_publish_done: false, last_published_at: null });
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    if (url.pathname.endsWith('/deploys/live')) return json({ live, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json(live ? [live] : []);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Not published yet') === true, 'the unpublished card');
  expect(host.textContent).not.toContain('Published. The new version is online.');

  live = run({ id: 1 });
  connection = hostConnection({ first_publish_done: true, last_published_at: '2026-12-17T10:00:04Z' });
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: homeKeys.live() });
    await queryClient.invalidateQueries({ queryKey: ['publishing-host'] });
  });
  await waitFor(() => host.textContent?.includes('Published. The new version is online.') === true, 'the published state');

  const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes('Cloudflare Pages'));
  if (!card) throw new Error('no Cloudflare Pages card');
  expect(card?.textContent).toContain('Live');
  expect(card?.querySelector('[role="status"]')?.textContent).toBe('Published. The new version is online.');
  expect(card?.textContent).not.toContain('Last publish failed');
});

test('a live publish already present when the page opens is not announced as new', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection() });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Saved and hidden') === true, 'the connected card');

  const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes('Cloudflare Pages'));
  if (!card) throw new Error('no Cloudflare Pages card');
  expect(card?.textContent).toContain('Live');
  expect(card?.textContent).toContain('Last publish');
  expect(card?.textContent).not.toContain('Published. The new version is online.');
});

test('a publish refused by the host key makes Replace key the main action', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({
        connected: true,
        environment: null,
        connection: hostConnection({
          last_failed_at: '2026-12-17T10:02:00Z',
          last_failure_reason: 'Cloudflare refused the API token; check the token, its Cloudflare Pages permission and the account ID.',
        }),
      });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 2, status: 'failed' }), run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  const text = 'Cloudflare Pages refused the key, so nothing was uploaded. It may have expired or been deleted. Replace the key, then publish again. Visitors still see the version from 12/17/2026, 10:00:04 AM.';
  await waitFor(() => host.textContent?.includes('Saved and hidden') === true, 'the connected card');

  const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes('Cloudflare Pages'));
  if (!card) throw new Error('no Cloudflare Pages card');
  expect(card?.textContent).toContain('Last publish failed');
  expect(card?.textContent).toContain(text);
  expect(button(card, 'Replace key')?.className).toContain('ui-btn-primary');
});

test('a host failure is explained once, in the host card', async () => {
  const reason = 'Cloudflare refused the API token; check the token, its Cloudflare Pages permission and the account ID.';
  const explanation = 'Cloudflare Pages refused the key, so nothing was uploaded. It may have expired or been deleted. Replace the key, then publish again. Visitors still see the version from 12/17/2026, 10:00:04 AM.';
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ last_failed_at: '2026-12-17T10:02:00Z', last_failure_reason: reason }) });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: run({ id: 2, status: 'failed', failure_reason: reason }) });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 2, status: 'failed' }), run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes(explanation) === true, 'the host failure explanation');

  const hostCard = cardByTitle(host, 'Cloudflare Pages');
  const liveCard = cardByTitle(host, 'Live site');
  expect(hostCard?.textContent).toContain(explanation);
  expect(liveCard?.textContent).toContain('Last publish failed');
  expect(liveCard?.textContent).toContain('Visitors still see');
  expect(liveCard?.textContent).not.toContain(reason);
  expect(liveCard?.querySelector('.pg-alert')).toBeNull();
});

test('replace key sends only the new key with the version shown when the dialog opened, closes the dialog and clears it', async () => {
  const posts: unknown[] = [];
  const versions: (string | null)[] = [];
  let status: unknown = { connected: true, environment: null, connection: hostConnection() };
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json(status);
    if (url.pathname.endsWith('/integrations/publishing/connection/replace-key')) {
      posts.push(JSON.parse(String(init?.body)));
      versions.push(new Headers(init?.headers).get('if-match'));
      return new Response(null, { status: 204 });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Replace key') !== undefined, 'the replace key button');
  const opener = button(host, 'Replace key');
  if (!opener) throw new Error('no replace key button');
  await act(async () => opener.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the replace key dialog');
  status = { upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0002', project: 'site-three' }) };
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: ['publishing-host'] });
  });
  await waitFor(() => host.textContent?.includes('site-three') === true, 'the newer connection behind the open dialog');

  const key = dialog().querySelector<HTMLInputElement>('input[type="password"]');
  if (!key) throw new Error('no replacement key field');
  expect(key.autocomplete).toBe('new-password');
  await fill(key, 'cf-replacement-secret');
  const replace = [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Replace Cloudflare Pages key');
  await act(async () => replace?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the replace key dialog to close');

  expect(posts).toEqual([{ key: 'cf-replacement-secret' }]);
  expect(versions).toEqual(['"7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001"']);
  expect(document.querySelector('input[type="password"]')).toBeNull();
  expect(document.body.innerHTML).not.toContain('cf-replacement-secret');
  expect(document.activeElement).toBe(opener);
});

test('a replacement key refusal is shown on the key field', async () => {
  const message = "the key can read the project but can't publish to it; it needs the permission Account, Cloudflare Pages, Edit";
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection() });
    if (url.pathname.endsWith('/integrations/publishing/connection/replace-key')) {
      return Response.json(
        { detail: 'validation failed', errors: [{ field: 'key', message }] },
        { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Replace key') !== undefined, 'the replace key button');
  await act(async () => button(host, 'Replace key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the replace key dialog');
  const key = dialog().querySelector<HTMLInputElement>('input[type="password"]');
  if (!key) throw new Error('no replacement key field');
  await fill(key, 'cf-read-only-secret');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Replace Cloudflare Pages key')?.click());
  await waitFor(() => dialog().textContent?.includes(message) === true, 'the replacement key refusal');

  expect(key.closest('.ui-field')?.textContent).toContain(message);
  expect(document.activeElement).toBe(key);
});

for (const gone of [
  { kind: 'cloudflare', reason: PAGES_PROJECT_MISSING },
  { kind: 'netlify', reason: 'The Netlify site does not exist.' },
]) {
  test(`disconnect doesn't promise that a deleted ${gone.kind} site stays online`, async () => {
    fakeApi((url) => {
      if (url.pathname.endsWith('/integrations/publishing')) {
        return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ kind: gone.kind, last_failed_at: '2026-12-17T10:02:00Z', last_failure_reason: gone.reason }) });
      }
      if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
      if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
      if (url.pathname.endsWith('/deploy-hooks')) return json([]);
      return undefined;
    });
    const { host } = await mount('administrator', '/publishing');
    await waitFor(() => button(host, 'Disconnect') !== undefined, 'the disconnect button');
    expect(host.textContent).toContain('no longer exists');
    await act(async () => button(host, 'Disconnect')?.click());
    await waitFor(() => document.querySelector('[role="alertdialog"]') !== null, 'the disconnect question');
    expect(dialog().textContent).toContain('Sill deletes the key and stops publishing there.');
    expect(dialog().textContent).not.toContain('stays online');
  });
}

test('disconnect asks first, cancel keeps the connection and confirm removes it', async () => {
  let status: unknown = { connected: true, environment: null, connection: hostConnection() };
  const deletes: string[] = [];
  const versions: (string | null)[] = [];
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/connection') && init?.method === 'DELETE') {
      deletes.push('delete');
      versions.push(new Headers(init?.headers).get('if-match'));
      status = { upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null };
      return new Response(null, { status: 204 });
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json(status);
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Disconnect') !== undefined, 'the disconnect button');
  await act(async () => button(host, 'Disconnect')?.click());
  await waitFor(() => document.querySelector('[role="dialog"], [role="alertdialog"]') !== null, 'the disconnect question');

  expect(dialog().textContent).toContain('Sill deletes the key and stops publishing there. The site stays online at https://site-two.pages.dev until you remove it at Cloudflare Pages. Disconnecting does not end the key itself. If it is still active, delete it at Cloudflare.');
  expect([...dialog().querySelectorAll('button')].some((b) => b.textContent === 'Keep connected')).toBe(true);
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Keep connected')?.click());
  await waitFor(() => document.querySelector('[role="dialog"], [role="alertdialog"]') === null, 'the disconnect question to close');
  expect(deletes).toEqual([]);
  expect(host.textContent).toContain('Saved and hidden');

  await act(async () => button(host, 'Disconnect')?.click());
  await waitFor(() => document.querySelector('[role="dialog"], [role="alertdialog"]') !== null, 'the disconnect question again');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Disconnect')?.click());
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: ['publishing-host'] });
  });
  await waitFor(() => host.textContent?.includes('Connect a host') === true, 'the empty host card after disconnect');
  expect(deletes).toEqual(['delete']);
  expect(versions).toEqual(['"7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001"']);
  expect(host.textContent).toContain('Connect Cloudflare Pages');
});

test('the key is nowhere in the document, storage or query cache after closing and after connect', async () => {
  let status: unknown = { connected: false, environment: null, connection: null };
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return json({ ok: true, projects: [{ id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' }] });
    }
    if (url.pathname.endsWith('/integrations/publishing/connection') && init?.method === 'PUT') {
      status = { upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ project: 'site-one', project_id: 'p1', address: 'https://site-one.pages.dev' }) };
      return json(hostConnection({ project: 'site-one', project_id: 'p1', address: 'https://site-one.pages.dev' }));
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json(status);
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  const secret = 'cf-secret-key';
  const assertSecretGone = () => {
    expect(document.documentElement.innerHTML).not.toContain(secret);
    expect(JSON.stringify(localStorage)).not.toContain(secret);
    expect(JSON.stringify(sessionStorage)).not.toContain(secret);
    expect(JSON.stringify(queryClient.getQueryCache().getAll().map((query) => [query.queryKey, query.state.data]))).not.toContain(secret);
  };

  await openConnectDialog(host);
  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  const account = dialog().querySelector<HTMLInputElement>('input[name="account_id"]');
  if (!key || !account) throw new Error('missing key or account field');
  await fill(key, secret);
  await fill(account, 'account-1');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Cancel')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the connect dialog to close');
  assertSecretGone();

  await openConnectDialog(host);
  await pasteKey(secret);
  await waitFor(projectPickerOpen, 'the project picker');
  await chooseProject('site-one');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Connect')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the connect dialog to close after connect');
  assertSecretGone();
});

test('an environment-configured connection is read-only and says the server configuration decides', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ upload_available: true, upload_unavailable_reason: '', connected: false, environment: { kind: 'cloudflare', project: 'env-site', address: 'https://env-site.pages.dev' }, connection: null });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('The server’s configuration decides this connection.') === true, 'the environment connection card');

  const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes('Cloudflare Pages'));
  if (!card) throw new Error('no Cloudflare Pages card');
  expect(card?.textContent).toContain('env-site');
  expect(card?.querySelector('a[href="https://env-site.pages.dev"]')).not.toBeNull();
  expect(card?.textContent).toContain('Connected');
  expect(card?.textContent).not.toContain('Publish changes automatically');
  expect(button(card, 'Replace key')).toBeUndefined();
  expect(button(card, 'Disconnect')).toBeUndefined();
});

test('an environment-configured connection without an address leaves the Address row out', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ upload_available: true, upload_unavailable_reason: '', connected: false, environment: { kind: 'cloudflare', project: 'env-site', address: '' }, connection: null });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('The server’s configuration decides this connection.') === true, 'the environment connection card');

  const card = cardByTitle(host, 'Cloudflare Pages');
  const labels = [...(card?.querySelectorAll('dt') ?? [])].map((el) => el.textContent);
  expect(labels).not.toContain('Address');
  expect(labels).toContain('Project');
});

test('an environment-configured connection does not promise uploads while the server cannot upload', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ upload_available: false, upload_unavailable_reason: 'publisher_off', connected: false, environment: { kind: 'cloudflare', project: 'env-site', address: 'https://env-site.pages.dev' }, connection: null });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('The server’s configuration decides this connection.') === true, 'the environment connection card');

  expect(host.textContent).toContain("This server isn't set up to upload the site. Add static and pages to PUBLISHERS in the server configuration, then restart Sill.");
  expect(button(host, 'Republish site')).toBeDefined();
  expect(button(host, 'Publish now')).toBeUndefined();
});

test('a restored connection says publishing is off and can be turned on again', async () => {
  const puts: unknown[] = [];
  let connection = hostConnection({ restored: true, enabled: false });
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/connection/settings')) {
      const body = JSON.parse(String(init?.body));
      puts.push(body);
      connection = hostConnection({ restored: false, enabled: true, auto_publish: Boolean(body.auto_publish) });
      return json(connection);
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  const warning = 'Publishing is off because this connection was restored from a backup. Turn it on again when the key should be used for publishing.';
  await waitFor(() => host.textContent?.includes(warning) === true, 'the restored warning');

  const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes(warning));
  if (!card) throw new Error('no restored host card');
  expect(card.querySelector('.ui-badge')?.textContent).toBe('Publishing is off');
  expect(card.textContent).not.toContain('Published. The new version is online.');
  expect(card.textContent).not.toContain('Nothing is uploaded until you press Publish now.');
  expect(button(host, 'Publish now')).toBeUndefined();
  expect(button(host, 'Republish site')).toBeDefined();

  const turnOn = button(host, 'Turn publishing on');
  expect(turnOn).toBeDefined();
  await act(async () => turnOn?.click());
  await waitFor(() => host.textContent?.includes(warning) === false, 'the restored warning to go');

  expect(puts).toEqual([{ auto_publish: false, enabled: true }]);
  expect(button(host, 'Publish now')).toBeDefined();
});

test('an unreadable saved key asks for a replacement and a checked replacement turns publishing on', async () => {
  let connection = hostConnection({ key: 'unreadable', enabled: false, auto_publish: false });
  const posts: unknown[] = [];
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/connection/replace-key')) {
      posts.push(JSON.parse(String(init?.body)));
      connection = hostConnection({ key: 'saved', enabled: true, auto_publish: false, version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0003' });
      return new Response(null, { status: 204 });
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  const warning = "The saved key can't be read any more, so publishing is off. Paste a new key to continue.";
  await waitFor(() => host.textContent?.includes(warning) === true, 'the unreadable-key warning');

  const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes('Cloudflare Pages'));
  if (!card) throw new Error('no host card');
  expect(card.textContent).toContain(warning);
  expect(card.querySelector('.ui-badge')?.textContent).toBe('Publishing is off');
  expect(button(card, 'Replace key')?.className).toContain('ui-btn-primary');
  expect(button(card, 'Turn publishing on')).toBeUndefined();

  await act(async () => button(card, 'Replace key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the replace key dialog');
  const key = dialog().querySelector<HTMLInputElement>('input[type="password"]');
  if (!key) throw new Error('no replacement key field');
  await fill(key, 'cf-replacement-secret');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Replace Cloudflare Pages key')?.click());
  await waitFor(() => host.textContent?.includes(warning) === false, 'the unreadable-key warning to go');

  expect(posts).toEqual([{ key: 'cf-replacement-secret' }]);
  expect(card.textContent).not.toContain(warning);
});

test('a connection switched off offers Turn publishing on and keeps automatic publishing disabled', async () => {
  const puts: unknown[] = [];
  let connection = hostConnection({ enabled: false, auto_publish: false });
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/connection/settings')) {
      const body = JSON.parse(String(init?.body));
      puts.push(body);
      connection = hostConnection({ enabled: Boolean(body.enabled), auto_publish: Boolean(body.auto_publish), version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0002' });
      return json(connection);
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Publishing is off') === true, 'the off state');

  expect(host.querySelector('[role="switch"]')?.getAttribute('aria-disabled')).toBe('true');
  const turnOn = button(host, 'Turn publishing on');
  expect(turnOn).toBeDefined();
  await act(async () => turnOn?.click());
  await waitFor(() => host.textContent?.includes('Turn publishing on before choosing automatic publishing.') === false, 'the off copy to go');

  expect(puts).toEqual([{ auto_publish: false, enabled: true }]);
  expect(button(host, 'Publish now')).toBeDefined();
});

test('a person with only integrations read sees the state and no change controls', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection() });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('editor', '/publishing');
  await waitFor(() => host.textContent?.includes('Saved and hidden') === true, 'the read-only host state');

  const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes('Cloudflare Pages'));
  if (!card) throw new Error('no Cloudflare Pages card');
  expect(card?.textContent).toContain('Publish changes automatically');
  expect(card?.querySelector('[role="switch"]')?.getAttribute('aria-disabled')).toBe('true');
  expect(button(card, 'Replace key')).toBeUndefined();
  expect(button(card, 'Disconnect')).toBeUndefined();
  expect(button(card, 'Turn publishing on')).toBeUndefined();
});

test('a person with only integrations read sees no connect button on an empty card', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('editor', '/publishing');
  await waitFor(() => host.textContent?.includes('Connect a host') === true, 'the read-only empty host card');

  expect(host.textContent).toContain('Cloudflare Pages');
  expect(button(host, 'Connect Cloudflare Pages')).toBeUndefined();
});

function changedElsewhere(host: HTMLElement): boolean {
  return [...host.querySelectorAll('[role="alert"]')].some((el) => el.textContent?.trim() === 'Someone else changed this connection. The latest state is shown.');
}

test('a conflict because someone else changed the connection refreshes the card instead of saving over it', async () => {
  let connection = hostConnection({ project: 'site-two' });
  let refused = true;
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/connection/settings')) {
      if (!refused) {
        connection = { ...connection, auto_publish: true };
        return json(connection);
      }
      connection = hostConnection({ first_publish_done: true, project: 'site-three', project_id: 'p3', address: 'https://site-three.pages.dev' });
      return Response.json(
        { detail: 'the publishing host connection changed since it was read' },
        { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.querySelector('[role="switch"]') !== null, 'the automatic publishing switch');
  await act(async () => host.querySelector<HTMLElement>('[role="switch"]')?.click());
  await waitFor(() => host.textContent?.includes('Someone else changed this connection. The latest state is shown.') === true, 'the conflict notice');
  await waitFor(() => host.textContent?.includes('site-three') === true, 'the refreshed connection');

  expect(host.querySelector('[role="switch"]')?.getAttribute('aria-checked')).toBe('false');

  refused = false;
  await act(async () => host.querySelector<HTMLElement>('[role="switch"]')?.click());
  await waitFor(() => host.querySelector('[role="switch"]')?.getAttribute('aria-checked') === 'true', 'the switch after the change that was saved');
  expect(changedElsewhere(host)).toBe(false);
});

test('turning on and replacing the key for a replaced project say to disconnect and connect again', async () => {
  const message = 'the project at the host is not the one that was connected; disconnect, then connect again';
  fakeApi((url) => {
    if (url.pathname.includes('/integrations/publishing/connection')) {
      return Response.json(
        { detail: message, errors: [{ field: 'project', message }] },
        { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ enabled: false }) });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Turn publishing on') !== undefined, 'the turn on button');
  await act(async () => button(host, 'Turn publishing on')?.click());
  await waitFor(() => host.querySelector('[role="alert"]')?.textContent === message, 'the refusal on the card');

  await act(async () => button(host, 'Replace key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the replace key dialog');
  const key = dialog().querySelector<HTMLInputElement>('input[type="password"]');
  if (!key) throw new Error('no replacement key field');
  await fill(key, 'cf-replacement-secret');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Replace Cloudflare Pages key')?.click());
  await waitFor(() => dialog().textContent?.includes(message) === true, 'the refusal in the dialog');
});

test('a disconnect or a switch for a connection someone else removed shows the empty card', async () => {
  for (const press of ['disconnect', 'switch']) {
    let status: unknown = { upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ first_publish_done: true, auto_publish: true }) };
    fakeApi((url) => {
      if (url.pathname.includes('/integrations/publishing/connection')) {
        status = { upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null };
        return Response.json(
          { detail: 'the publishing host connection changed since it was read' },
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      if (url.pathname.endsWith('/integrations/publishing')) return json(status);
      if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
      if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
      if (url.pathname.endsWith('/deploy-hooks')) return json([]);
      return undefined;
    });
    const { host } = await mount('administrator', '/publishing');
    await waitFor(() => button(host, 'Disconnect') !== undefined, 'the connected card');
    if (press === 'disconnect') {
      await act(async () => button(host, 'Disconnect')?.click());
      await waitFor(() => document.querySelector('[role="alertdialog"]') !== null, 'the disconnect question');
      await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Disconnect')?.click());
    } else {
      await act(async () => host.querySelector<HTMLElement>('[role="switch"]')?.click());
    }

    await waitFor(() => host.textContent?.includes('Connect a host') === true, `the empty host card after the ${press}`);
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
    expect(changedElsewhere(host)).toBe(true);
    expect(document.body.textContent).not.toContain('the publishing host connection changed since it was read');
  }
});

test('too many key tries shows the wait message in the dialog and keeps the key there', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return new Response(JSON.stringify({ detail: 'too many publishing host key checks' }), {
        status: 429,
        headers: { 'Content-Type': 'application/problem+json', 'Retry-After': '42' },
      });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey('cf-secret-key');
  await waitFor(() => dialog().textContent?.includes('Too many attempts. Wait a few minutes and try again.') === true, 'the too-many-tries message');

  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  expect(key?.value).toBe('cf-secret-key');
  expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('Too many attempts. Wait a few minutes and try again.');
});

test('every returned project is listed when the host answer is longer than one page at the host', async () => {
  const projects = Array.from({ length: 101 }, (_, index) => ({
    id: `p${index + 1}`,
    name: `site-${String(index + 1).padStart(3, '0')}`,
    address: `https://site-${String(index + 1).padStart(3, '0')}.pages.dev`,
    production_branch: 'main',
  }));
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) return json({ ok: true, projects });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey();
  await waitFor(projectPickerOpen, 'the project picker');

  await openProjectPicker();
  expect(projectOptions().length).toBe(101);
  expect(projectOptions()[100]?.textContent?.trim()).toBe('site-101site-101.pages.dev');
});

const publishFailureCases = [
  {
    name: 'too large',
    reason: 'The site is too large for Cloudflare Pages.',
    text: 'The site is too large for Cloudflare Pages, which takes at most 20,000 files of up to 25 MiB each. Make the site smaller, then publish again. For another host, create the files under Host it yourself. Visitors still see the version from 12/17/2026, 10:00:04 AM.',
  },
  {
    name: 'project missing',
    reason: 'The Cloudflare Pages project does not exist; create it with `wrangler pages project create`, then connect it again if it was connected in the admin.',
    text: 'The Cloudflare Pages project no longer exists. Create it at Cloudflare, then disconnect and connect again, or disconnect and connect another one.',
  },
  {
    name: 'project replaced',
    reason: 'The Cloudflare Pages project was replaced and has to be connected again.',
    text: 'The project at Cloudflare is not the one that was connected. Disconnect, then connect again.',
  },
  {
    name: 'timed out',
    reason: 'The Cloudflare Pages upload took longer than the upload timeout.',
    text: 'The upload to Cloudflare Pages took too long, so nothing was uploaded. Publish again. If it keeps happening, check the server’s connection to Cloudflare. Visitors still see the version from 12/17/2026, 10:00:04 AM.',
  },
  {
    name: 'not signed in',
    reason: 'The Cloudflare Pages upload is not signed in.',
    text: 'Cloudflare Pages was not signed in, so nothing was uploaded. Replace the key, then publish again. Visitors still see the version from 12/17/2026, 10:00:04 AM.',
  },
  {
    name: 'upload failed',
    reason: 'The Cloudflare Pages upload failed; the server log has the details.',
    text: 'The upload to Cloudflare Pages failed, so nothing was uploaded. Publish again. The server log has the details. Visitors still see the version from 12/17/2026, 10:00:04 AM.',
  },
];

for (const failure of publishFailureCases) {
  test(`a publish failed because it was ${failure.name} says the cause and next step`, async () => {
    fakeApi((url) => {
      if (url.pathname.endsWith('/integrations/publishing')) {
        return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ last_failed_at: '2026-12-17T10:02:00Z', last_failure_reason: failure.reason }) });
      }
      if (url.pathname.endsWith('/deploys/live')) {
        return json({ live: run({ id: 1 }), latest_failed: run({ id: 2, status: 'failed', failure_reason: failure.reason }) });
      }
      if (url.pathname.endsWith('/deploys')) return json([run({ id: 2, status: 'failed' }), run({ id: 1 })]);
      if (url.pathname.endsWith('/deploy-hooks')) return json([]);
      return undefined;
    });
    const { host } = await mount('administrator', '/publishing');
    await waitFor(() => host.textContent?.includes(failure.text) === true, 'the publish failure explanation');

    const card = [...host.querySelectorAll<HTMLElement>('.pg-card')].find((el) => el.textContent?.includes('Cloudflare Pages'));
  if (!card) throw new Error('no Cloudflare Pages card');
    expect(card?.textContent).toContain('Last publish failed');
    expect(card?.querySelector('[role="status"]')?.textContent).toBe(failure.text);
  });
}

test('a connect conflict closes the dialog and shows the connection someone else made', async () => {
  let status: unknown = { connected: false, environment: null, connection: null };
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return json({ ok: true, projects: [{ id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' }] });
    }
    if (url.pathname.endsWith('/integrations/publishing/connection') && init?.method === 'PUT') {
      status = { upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ project: 'site-three', project_id: 'p3', address: 'https://site-three.pages.dev' }) };
      return Response.json(
        { detail: 'a publishing host is already connected' },
        { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json(status);
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey('cf-secret-key');
  await waitFor(projectPickerOpen, 'the project picker');
  await chooseProject('site-one');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Connect')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the dialog to close after the conflict');

  await waitFor(() => host.textContent?.includes('site-three') === true, 'the other connection');
  expect(changedElsewhere(host)).toBe(true);
  expect(document.body.innerHTML).not.toContain('cf-secret-key');
});

test('connecting on a server that can no longer upload says that, not that someone changed the connection', async () => {
  let status: unknown = { upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null };
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return json({ ok: true, projects: [{ id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' }] });
    }
    if (url.pathname.endsWith('/integrations/publishing/connection') && init?.method === 'PUT') {
      status = { upload_available: false, upload_unavailable_reason: 'publisher_off', connected: false, environment: null, connection: null };
      return Response.json(
        { detail: 'this server is not set up to upload to a publishing host' },
        { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json(status);
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey('cf-secret-key');
  await waitFor(projectPickerOpen, 'the project picker');
  await chooseProject('site-one');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Connect')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the dialog to close');
  await waitFor(() => host.textContent?.includes("This server isn't set up to upload the site.") === true, 'the reason on the card');

  expect(changedElsewhere(host)).toBe(false);
});

test('a disconnect that fails for another reason keeps its question open', async () => {
  fakeApi((url) => {
    if (url.pathname.includes('/integrations/publishing/connection')) {
      return Response.json(
        { detail: 'a publish is running; try again when it is done' },
        { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection() });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Disconnect') !== undefined, 'the connected card');
  await act(async () => button(host, 'Disconnect')?.click());
  await waitFor(() => document.querySelector('[role="alertdialog"]') !== null, 'the disconnect question');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Disconnect')?.click());
  await settle();

  expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();
  expect(changedElsewhere(host)).toBe(false);
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Keep connected')?.click());
});

test('a replace-key conflict clears the key and shows the newest connection state', async () => {
  let status: unknown = { connected: true, environment: null, connection: hostConnection() };
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/connection/replace-key')) {
      status = { upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null };
      return Response.json(
        { detail: 'the publishing host connection changed since it was read' },
        { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json(status);
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Replace key') !== undefined, 'the replace key button');
  await act(async () => button(host, 'Replace key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the replace key dialog');
  const key = dialog().querySelector<HTMLInputElement>('input[type="password"]');
  if (!key) throw new Error('no replacement key field');
  await fill(key, 'cf-replacement-secret');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Replace Cloudflare Pages key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the replace key dialog to close after the conflict');

  await waitFor(() => host.textContent?.includes('Connect a host') === true, 'the empty host card after the conflict');
  expect(changedElsewhere(host)).toBe(true);
  expect(document.body.innerHTML).not.toContain('cf-replacement-secret');

  await openConnectDialog(host);
  expect(changedElsewhere(host)).toBe(false);
});

test('automatic publishing can be switched on after a successful publish', async () => {
  const puts: unknown[] = [];
  const versions: (string | null)[] = [];
  let connection = hostConnection();
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/connection/settings')) {
      const body = JSON.parse(String(init?.body));
      puts.push(body);
      versions.push(new Headers(init?.headers).get('if-match'));
      connection = hostConnection({ auto_publish: Boolean(body.auto_publish), enabled: Boolean(body.enabled) });
      return json(connection);
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.querySelector('[role="switch"]') !== null, 'the automatic publishing switch');
  await act(async () => host.querySelector<HTMLElement>('[role="switch"]')?.click());
  await waitFor(() => host.textContent?.includes('Every change that goes live in Sill is uploaded.') === true, 'automatic publishing on');

  expect(puts).toEqual([{ auto_publish: true, enabled: true }]);
  expect(versions).toEqual(['"7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001"']);
  expect(host.querySelector('[role="switch"]')?.getAttribute('aria-checked')).toBe('true');
});

test('switching automatic publishing on asks for the second step and is on after it', async () => {
  let proved = false;
  let connection = hostConnection();
  const sent: string[] = [];
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/session/proof')) {
      proved = true;
      return new Response(null, { status: 204 });
    }
    if (url.pathname.endsWith('/integrations/publishing/connection/settings')) {
      sent.push(`${String(init?.body)} ${new Headers(init?.headers).get('if-match')}`);
      if (!proved) return Response.json({ detail: 'second step proof is required', code: 'second_step_required' }, { status: 403 });
      connection = hostConnection({ auto_publish: true });
      return json(connection);
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.querySelector('[role="switch"]') !== null, 'the automatic publishing switch');
  await act(async () => host.querySelector<HTMLElement>('[role="switch"]')?.click());
  await waitFor(() => document.body.textContent?.includes("Confirm it's you") === true, 'the second-step dialog');
  expect(host.querySelector('[role="switch"]')?.getAttribute('aria-checked')).toBe('false');

  const password = document.querySelector<HTMLInputElement>('input[type="password"]');
  if (!password) throw new Error('no password field');
  await fill(password, 'pw');
  await act(async () => [...document.querySelectorAll('button')].find((b) => b.textContent === 'Continue')?.click());
  await waitFor(() => host.querySelector('[role="switch"]')?.getAttribute('aria-checked') === 'true', 'automatic publishing on after the proof');

  const write = '{"auto_publish":true,"enabled":true} "7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001"';
  expect(sent).toEqual([write, write]);
});

test('a restored connection with an unreadable key asks for the key first and offers turning on after it', async () => {
  const message = "the saved key can't be read any more; replace it";
  const warning = "The saved key can't be read any more, so publishing is off. Paste a new key to continue.";
  // The server learns the key is unreadable only when something tries to open it.
  let connection = hostConnection({ restored: true, enabled: false });
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/connection/settings')) {
      connection = hostConnection({ restored: true, enabled: false, key: 'unreadable', version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0002' });
      return Response.json(
        { detail: 'validation failed', errors: [{ field: 'key', message }] },
        { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/integrations/publishing/connection/replace-key')) {
      connection = hostConnection({ restored: true, enabled: false, version: '7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0003' });
      return new Response(null, { status: 204 });
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Turn publishing on') !== undefined, 'the restored card');
  await act(async () => button(host, 'Turn publishing on')?.click());
  await waitFor(() => host.textContent?.includes(warning) === true, 'the unreadable-key notice');

  const card = cardByTitle(host, 'Cloudflare Pages');
  if (!card) throw new Error('no host card');
  expect(button(card, 'Turn publishing on')).toBeUndefined();
  expect(button(card, 'Replace key')?.className).toContain('ui-btn-primary');
  expect(card.textContent).not.toContain('restored from a backup');
  expect(card.textContent).not.toContain(message);

  await act(async () => button(card, 'Replace key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the replace key dialog');
  const key = dialog().querySelector<HTMLInputElement>('input[type="password"]');
  if (!key) throw new Error('no replacement key field');
  await fill(key, 'cf-replacement-secret');
  await act(async () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Replace Cloudflare Pages key')?.click());
  await waitFor(() => button(host, 'Turn publishing on') !== undefined, 'turning on offered again');

  expect(cardByTitle(host, 'Cloudflare Pages')?.textContent).toContain('restored from a backup');
});

test('while uploads are unavailable the host card claims nothing is uploading or live', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({
        upload_available: false,
        upload_unavailable_reason: 'publisher_off',
        connected: true,
        environment: null,
        connection: hostConnection({ auto_publish: true, last_failed_at: null }),
      });
    }
    const running = run({ id: 2, kind: 'republish', status: 'running', finished_at: null });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([running, run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('A run is in progress.') === true && host.textContent.includes('site-two'), 'the connected card and the running publish');

  const card = cardByTitle(host, 'Cloudflare Pages');
  if (!card) throw new Error('no host card');
  expect(card.querySelector('.ui-badge')?.textContent).toBe('Publishing is off');
  expect(card.textContent).toContain("This server isn't set up to upload the site.");
  for (const claim of ['Uploading the files', 'Every change that goes live in Sill is uploaded.', 'press Publish now', 'Turn publishing on']) {
    expect(card.textContent).not.toContain(claim);
  }
  expect(card.querySelector('[role="switch"]')?.getAttribute('aria-disabled')).toBe('true');
});

test('a refusal to turn publishing on because of the key says what the key field says', async () => {
  const message = 'the host refused the API key';
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/connection/settings')) {
      return Response.json(
        { detail: 'validation failed', errors: [{ field: 'key', message }] },
        { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
      );
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ enabled: false }) });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => button(host, 'Turn publishing on') !== undefined, 'the turn on button');
  await act(async () => button(host, 'Turn publishing on')?.click());
  await waitFor(() => cardByTitle(host, 'Cloudflare Pages')?.querySelector('[role="alert"]') != null, 'the refusal');

  expect(cardByTitle(host, 'Cloudflare Pages')?.querySelector('[role="alert"]')?.textContent).toBe(message);
});

test('changing the token or the account id throws the accepted key and its projects away', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return json({ ok: true, projects: [{ id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' }] });
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  const checkButton = () => [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Check key');

  for (const [name, value] of [['key', 'another-key'], ['account_id', 'account-2']] as const) {
    await pasteKey();
    await waitFor(projectPickerOpen, 'the project picker');
    const field = dialog().querySelector<HTMLInputElement>(`input[name="${name}"]`);
    if (!field) throw new Error(`no ${name} field`);
    await fill(field, value);
    await settle();

    expect(dialog().textContent).not.toContain('Cloudflare accepted the key.');
    expect(dialog().textContent).not.toContain('Choose the project');
    expect(checkButton()).toBeDefined();
  }
});

test('an account with no Pages project says so and can be checked again', async () => {
  let projects: unknown[] = [];
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) return json({ ok: true, projects });
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey();
  const message = 'This account has no Pages project yet. Create one at Cloudflare, then check again.';
  await waitFor(() => dialog().textContent?.includes(message) === true, 'the no-projects message');

  expect(dialog().textContent).not.toContain('Choose the project');
  const again = [...dialog().querySelectorAll('button')].find((b) => b.textContent === 'Check again');
  expect(again).toBeDefined();
  projects = [{ id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' }];
  await act(async () => again?.click());
  await waitFor(projectPickerOpen, 'the project picker after checking again');
  expect(dialog().textContent).not.toContain(message);
});

test('an answer to a check of a key that was changed meanwhile is ignored', async () => {
  let answer: (() => void) | undefined;
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return new Promise<Response>((resolve) => {
        answer = () => resolve(json({ ok: true, projects: [{ id: 'p1', name: 'site-one', address: 'https://site-one.pages.dev', production_branch: 'main' }] }));
      });
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({ upload_available: true, upload_unavailable_reason: '', connected: false, environment: null, connection: null });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await openConnectDialog(host);
  await pasteKey();
  await waitFor(() => answer !== undefined, 'the check to reach the server');
  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  if (!key) throw new Error('no key field');
  await fill(key, 'another-key');
  await act(async () => answer?.());
  await settle();

  expect(dialog().textContent).not.toContain('Cloudflare accepted the key.');
  expect([...dialog().querySelectorAll('button')].some((b) => b.textContent === 'Check key')).toBe(true);
});

test.each([
  ['an environment connection is on screen beside a stored one', { kind: 'cloudflare', project: 'env-site', address: '' }, { last_failed_at: '2026-12-18T10:00:00Z', last_failure_reason: 'The Cloudflare Pages upload failed; the server log has the details.' }],
  ['the connection on screen has no failure of its own', null, {}],
])('the Live site card keeps its explanation when %s', async (_name, environment, over) => {
  const reason = 'The Cloudflare Pages upload failed; the server log has the details.';
  const failed = run({ id: 2, status: 'failed', failure_reason: reason });
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) {
      return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment, connection: hostConnection(over) });
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 1 }), latest_failed: failed });
    if (url.pathname.endsWith('/deploys')) return json([failed, run({ id: 1 })]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.textContent?.includes('Project') === true && cardByTitle(host, 'Live site')?.textContent?.includes('Visitors still see') === true, 'the cards');
  await settle();

  expect(cardByTitle(host, 'Live site')?.textContent).toContain(reason);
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

test.each([
  { kind: 'cloudflare', name: 'Cloudflare Pages', accepted: 'Cloudflare accepted the key. Choose the project.' },
  { kind: 'netlify', name: 'Netlify', accepted: 'Netlify accepted the key. Choose the site.' },
])('$name checks a key and connects the chosen project with the host request body', async ({ kind, name, accepted }) => {
  const sent: unknown[] = [];
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      sent.push(JSON.parse(String(init?.body)));
      return json({ ok: true, projects: [
        { id: 'p1', name: 'site-one', address: 'https://one.example', production_branch: '' },
        { id: 'p2', name: 'site-two', address: 'https://two.example', production_branch: '' },
      ] });
    }
    if (url.pathname.endsWith('/integrations/publishing/connection') && init?.method === 'PUT') {
      sent.push(JSON.parse(String(init.body)));
      return json(hostConnection({ kind, label: name }));
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys') || url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await act(async () => button(host, `Connect ${name}`)?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the connect dialog');
  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  if (!key) throw new Error('missing key');
  await fill(key, 'test-secret');
  const account = dialog().querySelector<HTMLInputElement>('input[name="account_id"]');
  if (kind === 'cloudflare') {
    if (!account) throw new Error('missing account');
    await fill(account, 'account-1');
  } else {
    expect(account).toBeNull();
    expect(dialog().textContent).not.toContain('Cloudflare');
    for (const text of ['User settings', 'Applications', 'Personal access tokens', 'New access token', 'expiry date', 'If a team requires single sign-on, allow the token for that team.', 'teams that require single sign-on and that you did not allow', 'no narrower']) {
      expect(dialog().textContent).toContain(text);
    }
    expect(dialog().querySelector('a[href="https://app.netlify.com/user/applications"]')).not.toBeNull();
  }
  await act(async () => pressCheckKey());
  await waitFor(projectPickerOpen, 'the project picker');
  expect(dialog().textContent).toContain(accepted);
  await chooseProject('site-two');
  await act(async () => button(dialog(), 'Connect')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the closed dialog');
  expect(sent).toEqual(kind === 'cloudflare' ? [
    { kind: 'cloudflare', key: 'test-secret', account_id: 'account-1' },
    { kind: 'cloudflare', key: 'test-secret', account_id: 'account-1', project: 'site-two' },
  ] : [
    { kind: 'netlify', key: 'test-secret' },
    { kind: 'netlify', key: 'test-secret', project: 'p2' },
  ]);
});

const connectedHostStates = [
  { state: 'live', over: {}, text: 'Live' },
  { state: 'first publish', over: { first_publish_done: false, last_published_at: null }, text: 'Not published yet' },
  { state: 'off', over: { enabled: false }, text: 'Publishing is off' },
  { state: 'restored', over: { restored: true, enabled: false }, text: 'restored from a backup' },
  { state: 'unreadable', over: { key: 'unreadable', enabled: false }, text: "can't be read" },
  { state: 'running', over: {}, text: 'Uploading the files to' },
  { state: 'live mode', over: {}, text: 'stays online as last uploaded' },
];

test.each(['cloudflare', 'netlify'])('%s names the connected host in every state and both dialogs', async (kind) => {
  const name = kind === 'netlify' ? 'Netlify' : 'Cloudflare Pages';
  let state = connectedHostStates[0];
  if (!state) throw new Error('no states');
  let replaced: unknown;
  const versions: (string | null)[] = [];
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/replace-key')) {
      replaced = JSON.parse(String(init?.body));
      versions.push(new Headers(init?.headers).get('If-Match'));
      return new Response(null, { status: 204 });
    }
    if (url.pathname.endsWith('/integrations/publishing')) return json({
      upload_available: state?.state !== 'live mode', upload_unavailable_reason: state?.state === 'live mode' ? 'render_mode' : '',
      connected: true, environment: null,
      connection: hostConnection({ kind, label: name, address: 'https://site.example', ...state?.over }),
    });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run(), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json(state?.state === 'running' ? [run({ status: 'running', kind: 'republish' })] : []);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  for (const next of connectedHostStates) {
    state = next;
    await act(async () => queryClient.refetchQueries());
    await settle();
    const card = cardByTitle(host, name);
    expect(card).toBeDefined();
    expect(card?.textContent).toContain(next.text);
    if (next.state === 'running') expect(card?.textContent).toContain(`Uploading the files to ${name}`);
    if (next.state === 'live mode') expect(card?.textContent).toContain(`The copy at ${name} stays online`);
    if (kind === 'netlify') expect(document.body.textContent).not.toContain('Cloudflare');
  }
  await act(async () => button(host, 'Replace key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'replace dialog');
  expect(dialog().textContent).toContain(`Replace the ${name} key`);
  expect(dialog().textContent).toContain(`checked by ${name}`);
  expect(button(dialog(), `Replace ${name} key`)).toBeDefined();
  // The project exists already, so nothing here may ask for a new one.
  expect(dialog().textContent).not.toContain('Create a Direct Upload project');
  expect(dialog().querySelector(`a[href="${kind === 'netlify' ? 'https://app.netlify.com/user/applications' : 'https://dash.cloudflare.com/profile/api-tokens'}"]`)).not.toBeNull();
  if (kind === 'netlify') expect(document.body.textContent).not.toContain('Cloudflare');
  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  if (!key) throw new Error('missing replacement key');
  await fill(key, 'replacement-secret');
  await act(async () => button(dialog(), `Replace ${name} key`)?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'replacement to finish');
  expect(replaced).toEqual({ key: 'replacement-secret' });
  expect(versions[0]).toBe('"7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001"');
  await act(async () => button(host, 'Disconnect')?.click());
  await waitFor(() => document.querySelector('[role="alertdialog"]') !== null, 'disconnect dialog');
  expect(document.body.textContent).toContain(`Disconnect ${name}?`);
  expect(document.body.textContent).toContain(`until you remove it at ${name}.`);
  if (kind === 'netlify') expect(document.body.textContent).not.toContain('Cloudflare');
});

const netlifyFailureCases = [
  { reason: 'Netlify refused the API key.', text: 'Netlify refused the key. It may have expired or been deleted. Replace the key, then publish again.' },
  { reason: 'The Netlify site does not exist.', text: 'The Netlify site no longer exists. Create a site at Netlify, then disconnect and connect again.' },
  { reason: 'Publishing is locked at Netlify; the ready deploy is not the published deploy.', text: 'Publishing is locked at Netlify. Unlock publishing at Netlify, then use Publish now.' },
  { reason: 'The Netlify site prevents production deploys through the API.', text: 'The Netlify site only allows Git production deploys. Allow production deploys through the API at Netlify, then use Publish now.' },
  { reason: 'Netlify allows no more deploys for now; Sill will try again later.', text: 'Netlify allows no more deploys for now. Sill tries again by itself. Publish now works too.' },
  { reason: 'The Netlify upload timed out.', text: 'The upload to Netlify took too long. Publish again. If it keeps happening, check the server’s connection to Netlify.' },
  { reason: 'The Netlify upload failed.', text: 'The upload to Netlify failed. Publish again. The server log has the details.' },
];

test.each([
  { kind: 'cloudflare', name: 'Cloudflare Pages', cases: publishFailureCases },
  { kind: 'netlify', name: 'Netlify', cases: netlifyFailureCases },
])('$name explains every server failure once on its host card', async ({ kind, name, cases }) => {
  if (kind === 'netlify') {
    const source = await Bun.file(new URL('../../api/internal/deploy/failure.go', import.meta.url)).text();
    const reasons = [...source.matchAll(/ReasonNetlify\w+\s*=\s*"([^"]+)"/g)].map((match) => match[1]);
    expect(reasons.sort()).toEqual(netlifyFailureCases.map((entry) => entry.reason).sort());
  }
  let failure = cases[0];
  if (!failure) throw new Error('no failure cases');
  fakeApi((url) => {
    const failed = run({ id: 2, status: 'failed', failure_reason: failure?.reason ?? '' });
    if (url.pathname.endsWith('/integrations/publishing')) return json({
      upload_available: true, upload_unavailable_reason: '', connected: true, environment: null,
      connection: hostConnection({ kind, label: name, last_failed_at: '2026-12-18T10:00:00Z', last_failure_reason: failure?.reason }),
    });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run(), latest_failed: failed });
    if (url.pathname.endsWith('/deploys')) return json([failed]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  for (const entry of cases) {
    failure = entry;
    await act(async () => queryClient.refetchQueries());
    await settle();
    expect(cardByTitle(host, name)?.textContent).toContain(entry.text);
    expect(cardByTitle(host, 'Live site')?.textContent).not.toContain(entry.reason);
    expect(cardByTitle(host, 'History')?.textContent).not.toContain(entry.reason);
    if (kind === 'netlify') expect(document.body.textContent).not.toContain('Cloudflare');
  }
});

test.each([false, true])('the rebuild section distinguishes external builds with hooks configured: %s', async (configured) => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([]);
    if (url.pathname.endsWith('/deploy-hooks')) return json(configured ? [
      { name: 'external', url: 'https://build.example/…abcd', enabled: true, runs: 'publish', last_run: null },
    ] : []);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  expect(host.textContent).not.toContain('Deploy hooks');
  if (configured) {
    const card = cardByTitle(host, 'Rebuild on another service');
    expect(card?.textContent).toContain('Sill calls these addresses after a publish, so that a service that builds the site itself starts a new build. To upload the finished site to a host, connect it above.');
    expect(card?.textContent).toContain('https://build.example/…abcd');
    expect(card?.textContent).toContain('DEPLOY_HOOKS');
  } else {
    expect(cardByTitle(host, 'Rebuild on another service')).toBeUndefined();
    const link = host.querySelector<HTMLAnchorElement>('a[href="https://github.com/sillcms/sill/blob/main/docs/guides/caching-and-publishing.md#deploy-hooks"]');
    expect(link?.textContent).toBe('Rebuild on another service');
    expect(link?.closest('.pg-card')).toBeNull();
  }
  expect(host.querySelector('input[name="url"]')).toBeNull();
});

test.each([
  { kind: 'cloudflare', name: 'Cloudflare Pages', empty: 'This account has no Pages project yet. Create one at Cloudflare, then check again.' },
  { kind: 'netlify', name: 'Netlify', empty: 'This account has no site yet. Create an empty one at Netlify, then check again.' },
])('$name keeps the key and announces fieldless errors through check, connect and replacement', async ({ kind, name, empty }) => {
  let answer = 'error';
  let connected = false;
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      if (answer === 'empty') return json({ ok: true, projects: [] });
      if (answer === 'good') return json({ ok: true, projects: [{ id: 'p1', name: 'site-one', address: 'https://site.example', production_branch: '' }] });
    }
    if (init?.method === 'POST' || init?.method === 'PUT') return Response.json({ detail: 'The host is unavailable. Try again later.', errors: [{ message: 'The host is unavailable. Try again later.' }] }, { status: 422 });
    if (url.pathname.endsWith('/integrations/publishing')) return json({
      upload_available: true, upload_unavailable_reason: '', connected, environment: null,
      connection: connected ? hostConnection({ kind, label: name }) : null,
    });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys') || url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host, queryClient } = await mount('administrator', '/publishing');
  await act(async () => button(host, 'Connect ' + name)?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'connection form');
  let key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  if (!key) throw new Error('missing key');
  await fill(key, 'kept-secret');
  const account = dialog().querySelector<HTMLInputElement>('input[name="account_id"]');
  if (account) await fill(account, 'account-1');
  await act(async () => pressCheckKey());
  await waitFor(() => dialog().querySelector('[role="alert"]') !== null, 'check error');
  expect(dialog().querySelector('form')?.firstElementChild?.textContent).toContain('The host is unavailable. Try again later.');
  expect(key.value).toBe('kept-secret');
  answer = 'empty';
  await act(async () => pressCheckKey());
  await waitFor(() => dialog().textContent?.includes(empty) === true, 'empty account');
  expect(dialog().querySelector('[role="combobox"]')).toBeNull();
  if (kind === 'netlify') expect(dialog().textContent).not.toContain('Cloudflare');
  answer = 'good';
  await act(async () => button(dialog(), 'Check again')?.click());
  await waitFor(projectPickerOpen, 'site choice');
  await chooseProject('site-one');
  await act(async () => button(dialog(), 'Connect')?.click());
  await waitFor(() => dialog().querySelector('[role="alert"]') !== null, 'connection error');
  expect(key.value).toBe('kept-secret');
  expect(dialog().querySelector('form')?.firstElementChild?.textContent).toContain('The host is unavailable. Try again later.');
  await act(async () => button(dialog(), 'Cancel')?.click());
  connected = true;
  await act(async () => queryClient.refetchQueries());
  await waitFor(() => button(host, 'Replace key') !== undefined, 'connected card');
  await act(async () => button(host, 'Replace key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'replacement form');
  key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  if (!key) throw new Error('missing replacement key');
  await fill(key, 'kept-replacement');
  await act(async () => button(dialog(), 'Replace ' + name + ' key')?.click());
  await waitFor(() => dialog().querySelector('[role="alert"]') !== null, 'replacement error');
  expect(key.value).toBe('kept-replacement');
  expect(dialog().querySelector('form')?.firstElementChild?.textContent).toContain('The host is unavailable. Try again later.');
  if (kind === 'netlify') expect(document.body.textContent).not.toContain('Cloudflare');
});

test('an unfamiliar connected host uses its server label and general key instructions', async () => {
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({
      upload_available: true, upload_unavailable_reason: '', connected: true, environment: null,
      connection: hostConnection({ kind: 'unfamiliar', label: 'Private host' }),
    });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys') || url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  expect(cardByTitle(host, 'Private host')).toBeDefined();
  await act(async () => button(host, 'Replace key')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'replacement dialog');
  expect(dialog().textContent).toContain('Replace the Private host key');
  expect(dialog().textContent).toContain('Create a replacement key at the connected host.');
  expect(document.body.textContent).not.toContain('Cloudflare');
  expect(document.body.textContent).not.toContain('Netlify');
});

test('a deleted Netlify site is not said to be online', async () => {
  const gone = 'The Netlify site does not exist.';
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({
      upload_available: true, upload_unavailable_reason: '', connected: true, environment: null,
      connection: hostConnection({ kind: 'netlify', label: 'Netlify', last_failed_at: '2026-12-18T10:00:00Z', last_failure_reason: gone }),
    });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run(), latest_failed: null });
    if (url.pathname.endsWith('/deploys') || url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  const card = cardByTitle(host, 'Netlify');
  expect(card?.textContent).toContain('The Netlify site no longer exists.');
  expect(card?.textContent).not.toContain('Visitors still see');
});

test('History keeps the reason of an earlier failure that the host card does not explain', async () => {
  const refused = 'Netlify refused the API key.';
  fakeApi((url) => {
    if (url.pathname.endsWith('/integrations/publishing')) return json({
      upload_available: true, upload_unavailable_reason: '', connected: true, environment: null,
      connection: hostConnection({ kind: 'netlify', label: 'Netlify', last_failed_at: '2026-12-18T10:00:00Z', last_failure_reason: refused }),
    });
    if (url.pathname.endsWith('/deploys/live')) return json({ live: run({ id: 2 }), latest_failed: null });
    if (url.pathname.endsWith('/deploys')) return json([
      run({ id: 3, status: 'failed', failure_reason: refused }), run({ id: 2 }), run({ id: 1, status: 'failed', failure_reason: refused }),
    ]);
    if (url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await waitFor(() => host.querySelectorAll('tr[data-status="failed"]').length === 2, 'both failed runs');
  const [newest, earlier] = host.querySelectorAll('tr[data-status="failed"]');
  expect(newest?.textContent).not.toContain(refused);
  expect(earlier?.textContent).toContain(refused);
});

for (const host of [
  { kind: 'cloudflare', label: 'Cloudflare Pages', keyHost: 'Cloudflare' },
  { kind: 'netlify', label: 'Netlify', keyHost: 'Netlify' },
]) {
  test(`both ${host.label} dialogs say to end the old key there`, async () => {
    fakeApi((url) => {
      if (url.pathname.endsWith('/integrations/publishing')) {
        return json({ upload_available: true, upload_unavailable_reason: '', connected: true, environment: null, connection: hostConnection({ kind: host.kind, label: host.label }) });
      }
      if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
      if (url.pathname.endsWith('/deploys') || url.pathname.endsWith('/deploy-hooks')) return json([]);
      return undefined;
    });
    const { host: page } = await mount('administrator', '/publishing');
    await waitFor(() => button(page, 'Replace key') !== undefined, 'the replace key button');
    await act(async () => button(page, 'Replace key')?.click());
    await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the replace key dialog');
    expect(dialog().textContent).toContain(`Sill does not end the old key. If it is still active, delete it at ${host.keyHost}.`);
    await act(async () => button(dialog(), 'Cancel')?.click());
    await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the closed dialog');
    await act(async () => button(page, 'Disconnect')?.click());
    await waitFor(() => document.querySelector('[role="alertdialog"]') !== null, 'the disconnect question');
    expect(dialog().textContent).toContain(`Disconnecting does not end the key itself. If it is still active, delete it at ${host.keyHost}.`);
  });
}

test('no site is chosen for the person, and the list and the warning show addresses', async () => {
  const puts: unknown[] = [];
  fakeApi((url, init) => {
    if (url.pathname.endsWith('/integrations/publishing/test')) {
      return json({ ok: true, projects: [
        { id: 'p1', name: 'site-one', address: 'https://one.example', production_branch: '' },
        { id: 'p2', name: 'site-two', address: 'https://two.example', production_branch: '' },
      ] });
    }
    if (url.pathname.endsWith('/integrations/publishing/connection')) {
      puts.push(JSON.parse(String(init?.body)));
      return json(hostConnection({ kind: 'netlify', label: 'Netlify' }));
    }
    if (url.pathname.endsWith('/deploys/live')) return json({ live: null, latest_failed: null });
    if (url.pathname.endsWith('/deploys') || url.pathname.endsWith('/deploy-hooks')) return json([]);
    return undefined;
  });
  const { host } = await mount('administrator', '/publishing');
  await act(async () => button(host, 'Connect Netlify')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') !== null, 'the connect dialog');
  const key = dialog().querySelector<HTMLInputElement>('input[name="key"]');
  if (!key) throw new Error('missing key');
  await fill(key, 'test-secret');
  await act(async () => pressCheckKey());
  await waitFor(projectPickerOpen, 'the site picker');
  expect(dialog().querySelector('[role="combobox"]')?.textContent).toContain('Choose a site');
  expect(button(dialog(), 'Connect')?.disabled).toBe(true);

  await openProjectPicker();
  expect(projectOptions().map((option) => option.textContent)).toEqual(['site-oneone.example', 'site-twotwo.example']);
  await act(async () => projectOptions()[1]?.click());
  await settle();
  expect(dialog().textContent).toContain("Publishing replaces what is online at two.example now, and at the site's other addresses.");
  expect(button(dialog(), 'Connect')?.disabled).toBe(false);

  // Another key may reach other sites, so the choice goes with the old one.
  await fill(key, 'second-secret');
  await act(async () => pressCheckKey());
  await waitFor(projectPickerOpen, 'the site picker for the second key');
  expect(dialog().querySelector('[role="combobox"]')?.textContent).toContain('Choose a site');
  expect(dialog().textContent).toContain('Publishing replaces what is online there now.');
  expect(button(dialog(), 'Connect')?.disabled).toBe(true);

  await chooseProject('site-two');
  await act(async () => button(dialog(), 'Connect')?.click());
  await waitFor(() => document.querySelector('[role="dialog"]') === null, 'the closed dialog');
  expect(puts).toEqual([{ kind: 'netlify', key: 'second-secret', project: 'p2' }]);
});
