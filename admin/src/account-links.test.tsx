/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { type LoginHistoryEntry, twoFactorStatusQuery } from './account-security';
import { type Profile, sessionQuery } from './api';
import { routeTree } from './routeTree.gen';

class SilentEventSource {
  addEventListener() {}
  close() {}
}
const realEventSource = globalThis.EventSource;
const realFetch = globalThis.fetch;
let mounted: { root: Root; queryClient: QueryClient } | undefined;

beforeEach(() => {
  Object.assign(globalThis, { EventSource: SilentEventSource });
});

afterEach(async () => {
  globalThis.fetch = realFetch;
  const page = mounted;
  mounted = undefined;
  if (page) {
    await act(async () => page.root.unmount());
    page.queryClient.clear();
  }
  Object.assign(globalThis, { EventSource: realEventSource });
  document.body.innerHTML = '';
});

const profile: Profile = {
  id: 'u1',
  email: 'a@example.com',
  name: 'Admin',
  role: 'administrator',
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
  capabilities: capabilitiesFor('administrator'),
  edits_own_published: editsOwnPublished('administrator'),
};

const json = (data: unknown, status = 200) =>
  new Response(JSON.stringify(status < 400 ? { data } : { detail: 'failed' }), {
    status,
    headers: { 'Content-Type': status < 400 ? 'application/json' : 'application/problem+json' },
  });

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 60));
  });
}

async function open(path: string, answer: (path: string) => Response | undefined): Promise<HTMLElement> {
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) => {
      const url = new URL(String(input), 'http://admin.test');
      return answer(url.pathname.replace('/api/v1/admin', '')) ?? json(null, 404);
    },
    { preconnect: realFetch.preconnect },
  );
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData(sessionQuery.queryKey, profile);
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [path] }),
    context: { queryClient },
    origin: 'http://admin.test',
  });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  mounted = { root, queryClient };
  await act(async () => {
    await router.load();
    root.render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  await settle();
  return host;
}

test('the Account card links to both sign-in pages under the names their navigation uses', async () => {
  const host = await open('/account', () => undefined);
  const links = [...host.querySelectorAll('.account-links a')].map((a) => [a.textContent, a.getAttribute('href')]);
  expect(links.slice(0, 2)).toEqual([
    ['Password and sign-in', '/account/sign-in'],
    ['Two-step and passkeys', '/account/security'],
  ]);
});

test('a failed two-step status request says so and can be tried again', async () => {
  let failing = true;
  const host = await open('/account/sign-in', (path) =>
    path === '/security/two-factor'
      ? failing
        ? json(null, 500)
        : json({ enabled: true, required: false, recovery_codes_remaining: 8 })
      : undefined,
  );
  expect(host.textContent).toContain('Could not load the two-step status.');
  expect(host.textContent).not.toContain('Authenticator app off');
  failing = false;
  const again = [...host.querySelectorAll('button')].find((b) => b.textContent === 'Try again');
  if (!again) throw new Error('no Try again button');
  await act(async () => again.click());
  await settle();
  expect(host.textContent).toContain('Authenticator app on');
});

test('a failed two-step status refresh replaces the cached status and its badge', async () => {
  let failing = false;
  const host = await open('/account/sign-in', (path) =>
    path === '/security/two-factor'
      ? failing
        ? json(null, 500)
        : json({ enabled: true, required: false, recovery_codes_remaining: 8 })
      : undefined,
  );
  const badge = () => host.querySelector('.account-security-list .ui-badge')?.textContent;
  expect(host.textContent).toContain('Authenticator app on');
  expect(badge()).toBe('On');
  failing = true;
  await act(async () => {
    await mounted?.queryClient.invalidateQueries({ queryKey: twoFactorStatusQuery.queryKey });
  });
  await settle();
  expect(host.textContent).toContain('Could not load the two-step status.');
  expect(badge()).toBeUndefined();
  failing = false;
  const again = [...host.querySelectorAll('button')].find((b) => b.textContent === 'Try again');
  if (!again) throw new Error('no Try again button');
  await act(async () => again.click());
  await settle();
  expect(host.textContent).not.toContain('Could not load the two-step status.');
  expect(badge()).toBe('On');
});

test('a two-step status refresh answered 404 replaces a cached on with off', async () => {
  let removed = false;
  const host = await open('/account/sign-in', (path) =>
    path === '/security/two-factor' && !removed ? json({ enabled: true, required: true, recovery_codes_remaining: 8 }) : undefined,
  );
  expect(host.textContent).toContain('Authenticator app on · required for your role');
  removed = true;
  await act(async () => {
    await mounted?.queryClient.invalidateQueries({ queryKey: twoFactorStatusQuery.queryKey });
  });
  await settle();
  expect(host.textContent).toContain('Authenticator app off');
  expect(host.querySelector('.account-security-list .ui-badge')).toBeNull();
});

test('a server without two-step verification answers 404, which reads as off', async () => {
  const host = await open('/account/sign-in', () => undefined);
  expect(host.textContent).toContain('Authenticator app off');
  expect(host.textContent).not.toContain('Could not load the two-step status.');
});

test('Change password on the login history is one link, not a button inside a link', async () => {
  const attempt: LoginHistoryEntry = {
    id: 'l1',
    email: 'a@example.com',
    created_at: '2026-12-01T10:00:00Z',
    device: 'Firefox on Linux',
    user_agent: 'Firefox',
    ip_address: '192.0.2.1',
    method: 'password',
    success: false,
  };
  const host = await open('/account/login-history', (path) => (path === '/login-history' ? json([attempt]) : undefined));
  const link = host.querySelector('.security-note a');
  expect(link?.textContent).toBe('Change password');
  expect(link?.getAttribute('href')).toBe('/account/sign-in');
  expect(host.querySelector('a button')).toBeNull();
});
