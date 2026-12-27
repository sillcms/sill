/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type AdminSession, type LoginHistoryEntry, loginHistoryParams, type SignInAlert } from './account-security';
import { type Profile, sessionQuery } from './api';
import { routeTree } from './routeTree.gen';

class SilentEventSource {
  addEventListener() {}
  close() {}
}
const realEventSource = globalThis.EventSource;
const realFetch = globalThis.fetch;
const realClick = HTMLAnchorElement.prototype.click;
const cleanups: (() => Promise<void>)[] = [];
let asked: Request[] = [];
let saved: string[] = [];

beforeEach(() => {
  asked = [];
  saved = [];
  HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
    saved.push(this.download);
  };
  Object.assign(globalThis, { EventSource: SilentEventSource });
});
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  globalThis.fetch = realFetch;
  HTMLAnchorElement.prototype.click = realClick;
  Object.assign(globalThis, { EventSource: realEventSource });
  document.body.innerHTML = '';
});

const profile: Profile = {
  id: 'u1',
  email: 'a@example.com',
  name: 'Ada',
  role: 'author',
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
  capabilities: capabilitiesFor('author'),
  edits_own_published: editsOwnPublished('author'),
};
const attempt: LoginHistoryEntry = {
  id: 'l1',
  email: 'a@example.com',
  created_at: '2026-12-01T10:00:00Z',
  device: 'Firefox on Linux',
  user_agent: 'Firefox',
  ip_address: '192.0.2.1',
  method: 'oidc',
  success: false,
};
const alert: SignInAlert = {
  id: 'a1',
  failed_attempts: 6,
  first_failed_at: '2026-12-01T10:00:00Z',
  last_failed_at: '2026-12-01T10:05:00Z',
  succeeded_at: null,
};

const historyPage = (data: LoginHistoryEntry[], total = data.length) =>
  Response.json({ data, totals: { total, signed_in: 0, failed: total }, export_limit: 10_000 });

const settle = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 60)); });

async function open(path: string, answer: (path: string, method: string) => Response | undefined, user = profile) {
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://admin.test');
      const request = new Request(url, init);
      asked.push(request);
      return answer(url.pathname.replace('/api/v1/admin', ''), request.method) ?? Response.json({ detail: 'not found' }, { status: 404 });
    },
    { preconnect: realFetch.preconnect },
  );
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(sessionQuery.queryKey, user);
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [path] }),
    context: { queryClient },
    origin: 'http://admin.test',
  });
  const host = document.body.appendChild(document.createElement('div'));
  const root = createRoot(host);
  await act(async () => {
    await router.load();
    root.render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  cleanups.push(async () => {
    await act(async () => root.unmount());
    queryClient.clear();
  });
  await settle();
  return { host, router };
}

const button = (name: string) => [...document.querySelectorAll('button')].find((b) => b.textContent === name);
const lastAsked = (path: string) => asked.map((r) => new URL(r.url)).filter((url) => url.pathname === `/api/v1/admin${path}`).at(-1);

test('days in the filter run from local midnight to the midnight after the last day', () => {
  const query = loginHistoryParams({ from: '2026-12-01', to: '2026-12-03' });
  expect(query.get('from')).toBe(new Date(2026, 11, 1).toISOString());
  expect(query.get('to')).toBe(new Date(2026, 11, 4).toISOString());
});

test('the server filters, counts and pages the history the address asks for', async () => {
  const { host } = await open('/account/login-history?result=failed&method=oidc&from=2026-12-01&page=2', (path) =>
    path === '/login-history' ? historyPage([attempt], 101) : path === '/login-history/alerts' ? Response.json({ data: [] }) : undefined,
  );
  expect(Object.fromEntries(lastAsked('/login-history')?.searchParams ?? [])).toEqual({
    result: 'failed',
    method: 'oidc',
    from: new Date(2026, 11, 1).toISOString(),
    limit: '100',
    offset: '100',
  });
  expect(host.textContent).toContain('101 attempts: 0 signed in, 101 failed.');
  expect(host.textContent).toContain('101–101 of 101');
  expect(host.querySelector('.history-row:not(.security-row-head)')?.textContent).toContain('Single sign-on');
  expect(button('Next')?.disabled).toBe(true);
});

test('the recorded provider name is shown and an empty one falls back to the key', async () => {
  const rows: LoginHistoryEntry[] = [
    { ...attempt, id: 'l1', provider_key: 'main', provider_name: 'Google Workspace' },
    { ...attempt, id: 'l2', provider_key: 'old-team', provider_name: '' },
    { ...attempt, id: 'l3' },
  ];
  const { host } = await open('/account/login-history', (path) => {
    if (path === '/login-history') return historyPage(rows);
    if (path === '/session/oidc') {
      return Response.json({
        data: {
          enabled: true,
          name: 'Main IdP',
          providers: [
            { key: 'main', name: 'Main IdP' },
            { key: 'team', name: 'Team IdP' },
          ],
        },
      });
    }
    return undefined;
  });
  const shown = [...host.querySelectorAll('.history-row:not(.security-row-head)')].map((row) =>
    [...row.querySelectorAll('.security-meta')].at(-1)?.textContent,
  );
  expect(shown).toEqual(['Single sign-on · Google Workspace', 'Single sign-on · old-team', 'Single sign-on']);
  expect(lastAsked('/session/oidc')).toBeUndefined();
});

test('changing the result starts at page 1 and keeps the other filters', async () => {
  const { host, router } = await open('/account/login-history?method=password&page=2', (path) => (path === '/login-history' ? historyPage([attempt], 150) : undefined));
  await act(async () => [...host.querySelectorAll<HTMLElement>('.ui-seg-item')].find((item) => item.textContent === 'Failed')?.click());
  await settle();
  expect(router.state.location.search).toEqual({ page: 1, result: 'failed', method: 'password' });
  expect(lastAsked('/login-history')?.searchParams.get('offset')).toBe('0');
});

test('the download is the file the server makes for the whole filter', async () => {
  const { host } = await open('/account/login-history?result=failed', (path) => {
    if (path === '/login-history') return historyPage([attempt], 12_000);
    if (path === '/login-history/export') return new Response('time,result\n', { headers: { 'Content-Disposition': 'attachment; filename="login-history.csv"' } });
    return undefined;
  });
  expect(host.textContent).toContain(`The CSV has the newest ${(10_000).toLocaleString()}.`);
  await act(async () => button('Download CSV')?.click());
  await settle();
  expect(lastAsked('/login-history/export')?.search).toBe('?result=failed');
  expect(saved).toEqual(['login-history.csv']);
});

test('It was me dismisses the alert, which leaves the page', async () => {
  let alerts = [alert];
  const { host } = await open('/account/login-history', (path, method) => {
    if (path === '/login-history') return historyPage([attempt]);
    if (path === '/login-history/alerts') return Response.json({ data: alerts });
    if (path === '/login-history/alerts/a1/dismiss' && method === 'POST') {
      alerts = [];
      return new Response(null, { status: 204 });
    }
    return undefined;
  });
  expect(host.querySelector('.security-note')?.textContent).toContain('6 failed sign-ins on your account');
  await act(async () => button('It was me')?.click());
  await settle();
  expect(host.querySelector('.security-note')).toBeNull();
});

test('an alert says when a sign-in succeeded, and only its owner can dismiss it', async () => {
  const viewed: Profile = {
    ...profile,
    impersonation: {
      id: 'i1', administrator_id: 'a1', administrator_name: 'Admin', target_id: 'u1', target_name: 'Ada', reason: 'check',
      started_at: '2026-12-01T10:00:00Z', expires_at: '2026-12-01T10:30:00Z',
      ended_at: null, end_cause: '', active: true,
    },
  };
  const { host } = await open('/account/login-history', (path) => {
    if (path === '/login-history') return historyPage([attempt]);
    if (path === '/login-history/alerts') return Response.json({ data: [{ ...alert, succeeded_at: '2026-12-01T10:06:00Z' }] });
    return undefined;
  }, viewed);
  expect(host.querySelector('.security-note h3')?.textContent).toBe('Someone signed in after 6 failed tries');
  expect(button('It was me')).toBeUndefined();
});

test('a session shows how it was signed in and whether it is kept', async () => {
  const session: AdminSession = {
    id: 's1', current: true, device: 'Firefox on Linux', ip_address: '192.0.2.1', user_agent: 'Firefox',
    created_at: '2026-12-01T10:00:00Z', last_seen_at: '2026-12-01T10:00:00Z', expires_at: '2027-03-01T10:00:00Z',
    method: 'totp', keep_signed_in: true,
  };
  const { method: _, ...older } = session;
  const { host } = await open('/account/sessions', (path) =>
    path === '/sessions' ? Response.json({ data: [session, { ...older, id: 's2', current: false, keep_signed_in: false }] }) : undefined,
  );
  expect([...host.querySelectorAll('.security-device small')].map((el) => el.textContent)).toEqual([
    'Signed in with an authenticator code · Kept signed in',
    'Browser session',
  ]);
});
