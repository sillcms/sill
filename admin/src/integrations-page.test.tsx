/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { AnalyticsConnection } from './analytics';
import { type Profile, sessionQuery } from './api';
import { routeTree } from './routeTree.gen';

// The real route tree mounts the shell, which opens the admin event stream; this one never connects.
class SilentEventSource {
  addEventListener() {}
  close() {}
}
Object.assign(globalThis, { EventSource: SilentEventSource });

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
    can_publish: true,
    capabilities: capabilitiesFor(role),
    edits_own_published: editsOwnPublished(role),
  };
}

type Call = { method: string; path: string; body: unknown };

// A fake API holding one analytics connection, answering the three routes the screen uses.
function fakeApi(start: AnalyticsConnection, opts: { lastVisitAt?: string; rejectSiteId?: string; rejectProvider?: boolean } = {}) {
  let saved = start;
  const calls: Call[] = [];
  const fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://localhost');
    const method = init?.method ?? 'GET';
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
    calls.push({ method, path: url.pathname, body });
    if (url.pathname === '/api/v1/admin/integrations/analytics' && method === 'PUT') {
      const next = AnalyticsInputSchemaLike(body);
      if (opts.rejectProvider) {
        return Response.json(
          { title: 'Unprocessable Entity', status: 422, detail: 'validation failed', errors: [{ field: 'provider', message: 'provider is not supported' }] },
          { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      if (opts.rejectSiteId !== undefined && next.site_id === opts.rejectSiteId) {
        return Response.json(
          { title: 'Unprocessable Entity', status: 422, detail: 'validation failed', errors: [{ field: 'site_id', message: 'site_id must be a lowercase domain name without a scheme or path' }] },
          { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      saved = next;
      return Response.json({ data: saved });
    }
    if (url.pathname === '/api/v1/admin/integrations/analytics') return Response.json({ data: saved });
    if (url.pathname === '/api/v1/admin/integrations/analytics/status') {
      return Response.json({ data: { connected: saved.provider !== null, provider: saved.provider, api_key_set: false, last_visit_at: saved.provider ? (opts.lastVisitAt ?? null) : null } });
    }
    if (url.pathname === '/api/v1/admin/integrations') return Response.json({ data: { items: [], counts: { total: 0, connected: 0, attention: 0, not_connected: 0 }, webhooks: { endpoints: 2, off: 1 } } });
    return Response.json({ detail: 'not found' }, { status: 404 });
  };
  globalThis.fetch = Object.assign(fetch, { preconnect: realFetch.preconnect });
  return { calls, puts: () => calls.filter((c) => c.method === 'PUT') };
}

function AnalyticsInputSchemaLike(body: unknown): AnalyticsConnection {
  if (typeof body !== 'object' || body === null) throw new Error('PUT without a JSON object');
  const provider = 'provider' in body && body.provider === 'plausible' ? 'plausible' : null;
  const siteId = 'site_id' in body && typeof body.site_id === 'string' ? body.site_id : null;
  const show = 'show_home_card' in body && body.show_home_card === true;
  return provider ? { provider, site_id: siteId, show_home_card: show } : { provider: null, site_id: null, show_home_card: false };
}

const disconnected: AnalyticsConnection = { provider: null, site_id: null, show_home_card: false };
const connected: AnalyticsConnection = { provider: 'plausible', site_id: 'example.com', show_home_card: true };

async function mount(role: Profile['role']) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profile(role));
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: ['/integrations'] }),
    context: { queryClient: client },
    origin: 'http://localhost',
  });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  return { host, unmount: () => act(async () => mounted.unmount()) };
}

async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${document.body.textContent}`);
}

const text = () => document.body.textContent ?? '';
function button(label: string, scope: ParentNode = document): HTMLButtonElement {
  const found = [...scope.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no ${label} button`);
  return found;
}
function siteIdInput(): HTMLInputElement {
  const input = document.querySelector('input[name="site_id"]');
  if (!(input instanceof HTMLInputElement)) throw new Error('no site ID input');
  return input;
}
async function typeSiteId(value: string) {
  const input = siteIdInput();
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
async function submit() {
  const form = document.querySelector('form[aria-label="Analytics connection"]');
  if (!(form instanceof HTMLFormElement)) throw new Error('no analytics form');
  await act(async () => form.requestSubmit());
}

test('a site with no analytics shows not connected and the connect form', async () => {
  fakeApi(disconnected);
  const page = await mount('administrator');
  try {
    await until(() => text().includes('Not connected') && document.querySelector('input[name="site_id"]') !== null, 'the status and form');
    expect(button('Connect')).toBeDefined();
    expect(text()).not.toContain('Disconnect');
    expect(text()).toContain('not here');
  } finally {
    await page.unmount();
  }
});

test('a site ID in the wrong format shows the format error and saves nothing', async () => {
  const api = fakeApi(disconnected);
  const page = await mount('administrator');
  try {
    await until(() => document.querySelector('input[name="site_id"]') !== null, 'the form');
    for (const wrong of ['https://example.com', 'Example.com', 'example.com/blog']) {
      await typeSiteId(wrong);
      await submit();
      await until(() => text().includes('lowercase domain without https://'), `the format error for ${wrong}`);
    }
    expect(api.puts()).toEqual([]);
  } finally {
    await page.unmount();
  }
});

test('connecting saves the provider and site ID, then the status shows connected with no visits yet', async () => {
  const api = fakeApi(disconnected);
  const page = await mount('administrator');
  const directoryReads = () => api.calls.filter((c) => c.path === '/api/v1/admin/integrations').length;
  try {
    await until(() => document.querySelector('input[name="site_id"]') !== null && directoryReads() === 1, 'the form');
    await typeSiteId('example.com');
    await submit();
    await until(() => directoryReads() === 2, 'the directory to load again');
    await until(() => text().includes('Connected') && text().includes('No visits arriving yet.'), 'the connected status');
    expect(api.puts().map((c) => c.body)).toEqual([{ provider: 'plausible', site_id: 'example.com', show_home_card: false }]);
    expect(button('Disconnect')).toBeDefined();
  } finally {
    await page.unmount();
  }
});

test('a 422 from the server lands on the site ID field', async () => {
  fakeApi(disconnected, { rejectSiteId: 'example.com' });
  const page = await mount('administrator');
  try {
    await until(() => document.querySelector('input[name="site_id"]') !== null, 'the form');
    await typeSiteId('example.com');
    await submit();
    await until(() => text().includes('site_id must be a lowercase domain name'), 'the server error');
    expect(siteIdInput().getAttribute('aria-invalid')).toBe('true');
    expect(text()).toContain('Not connected');
  } finally {
    await page.unmount();
  }
});

test('a 422 naming the provider shows in the form alert', async () => {
  fakeApi(disconnected, { rejectProvider: true });
  const page = await mount('administrator');
  try {
    await until(() => document.querySelector('input[name="site_id"]') !== null, 'the form');
    await typeSiteId('example.com');
    await submit();
    await until(() => text().includes('validation failed'), 'the form alert');
    expect(document.querySelector('form[aria-label="Analytics connection"] [role="alert"]')?.textContent).toContain('validation failed');
  } finally {
    await page.unmount();
  }
});

test('the status shows the time of the last counted visit the API reports', async () => {
  fakeApi(connected, { lastVisitAt: '2026-12-17T09:30:00Z' });
  const page = await mount('administrator');
  try {
    await until(() => document.querySelector('time[datetime="2026-12-17T09:30:00Z"]') !== null, 'the last visit time');
    expect(text()).toContain('Counted');
    expect(text()).not.toContain('No visits arriving yet.');
  } finally {
    await page.unmount();
  }
});

test('disconnect asks first, then clears the connection and shows not connected', async () => {
  const api = fakeApi(connected);
  const page = await mount('administrator');
  try {
    await until(() => [...document.querySelectorAll('button')].some((b) => b.textContent === 'Disconnect'), 'the Disconnect button');
    await act(async () => button('Disconnect').click());
    await until(() => text().includes('Disconnect analytics?'), 'the confirmation');
    expect(api.puts()).toEqual([]);
    const dialog = document.querySelector('[role="alertdialog"]');
    if (!dialog) throw new Error('no confirmation dialog');
    await act(async () => button('Disconnect', dialog).click());
    await until(() => text().includes('Not connected'), 'the disconnected status');
    expect(api.puts().map((c) => c.body)).toEqual([{ provider: null }]);
    expect(button('Connect')).toBeDefined();
  } finally {
    await page.unmount();
  }
});

test('an editor sees the status but no connect form, and never asks for the connection settings', async () => {
  const api = fakeApi(connected);
  const page = await mount('editor');
  try {
    await until(() => text().includes('Connected'), 'the status');
    expect(text()).toContain('Only administrators can connect or disconnect analytics.');
    expect(document.querySelector('form[aria-label="Analytics connection"]')).toBeNull();
    expect(api.calls.some((c) => c.path === '/api/v1/admin/integrations/analytics')).toBe(false);
  } finally {
    await page.unmount();
  }
});
