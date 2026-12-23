/// <reference types="bun" />
import './test-dom';
import { afterEach, beforeEach, expect, setSystemTime, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { noteActivity, recordExpiry, resetOwnSession, sessionState } from './session-expiry';
import { SessionWatch } from './SessionDialogs';

const t0 = Date.parse('2026-12-20T10:00:00Z');
const minute = 60_000;
const iso = (at: number) => new Date(at).toISOString();
const realFetch = globalThis.fetch;
const realSetInterval = window.setInterval;

let now = t0;
let ticks: (() => void)[] = [];
let asked: string[] = [];
let answer: () => Response = () => new Response(null, { status: 503 });
const cleanups: (() => Promise<void>)[] = [];

beforeEach(() => {
  now = t0;
  setSystemTime(now);
  ticks = [];
  asked = [];
  localStorage.clear();
  resetOwnSession();
  // The watcher's own one-second timer, run by hand; every other timer stays real.
  const fake = (fn: () => void, ms: number) => {
    if (ms !== 1000) return realSetInterval(fn, ms);
    ticks.push(fn);
    return 0;
  };
  Object.assign(window, { setInterval: fake });
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0]) => {
      asked.push(new URL(String(input), 'http://localhost').pathname.replace('/api/v1/admin', ''));
      return answer();
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
  sessionState.signedIn();
  globalThis.fetch = realFetch;
  Object.assign(window, { setInterval: realSetInterval });
  setSystemTime();
  localStorage.clear();
  resetOwnSession();
});

async function second(count = 1) {
  for (let i = 0; i < count; i++) {
    now += 1000;
    setSystemTime(now);
    await act(async () => {
      for (const t of ticks) t();
    });
  }
}
async function jump(ms: number) {
  now += ms - 1000;
  await second();
}

async function mount() {
  const root = createRootRoute({ component: SessionWatch });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
  await router.load();
  const host = document.body.appendChild(document.createElement('div'));
  const mounted = createRoot(host);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  );
  cleanups.push(async () => {
    await act(async () => mounted.unmount());
    host.remove();
  });
}
const dialog = () => document.querySelector<HTMLElement>('[role="alertdialog"]');

test('one dialog node stays from the first warning through a check that confirms the same expiry', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  expect(dialog()).toBeNull();
  await jump(minute);
  const first = dialog();
  expect(first?.textContent).toContain('You will be signed out in 5:00');
  // A request in another tab; the server says it did not move the expiry.
  noteActivity(now + 500);
  answer = () => Response.json({ data: { expires_at: iso(t0 + 6 * minute) } });
  await second(3);
  expect(asked).toEqual(['/session/expiry']);
  expect(dialog()).toBe(first);
  expect(dialog()?.textContent).toContain('You will be signed out in 4:57');
});

test('while checks fail, the warning stays and the checks spread out', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  await jump(minute);
  const first = dialog();
  answer = () => new Response(null, { status: 503 });
  noteActivity(now + 500);
  await second(60);
  // At 1, 2, 4, 8, 16 and 32 seconds: each wait is twice the one before.
  expect(asked.length).toBe(6);
  expect(dialog()).toBe(first);
});

test('Stay in one tab closes the warning in another, and a sign-out opens the sign-in dialog', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  await jump(minute);
  expect(dialog()?.textContent).toContain('Are you still there?');
  // Another tab writes only to storage.
  const stored = (change: object) => localStorage.setItem('sill.session', JSON.stringify({ ...JSON.parse(localStorage.getItem('sill.session') ?? '{}'), ...change }));
  stored({ expiresAt: now + 6 * minute, checkedAt: now });
  await second();
  expect(dialog()).toBeNull();
  expect(asked).toEqual([]);
  stored({ endedAt: now, signedOutAt: now });
  await second();
  expect(dialog()?.textContent).toContain('Your session ended');
  expect(sessionState.get()).toMatchObject({ ended: true, signedOut: true });
});

test('a 401 on the check at the expiry time opens the sign-in dialog', async () => {
  recordExpiry(iso(t0 + 6 * minute));
  await mount();
  answer = () => Response.json({ detail: 'unauthorized' }, { status: 401 });
  await jump(6 * minute);
  await second();
  expect(dialog()?.textContent).toContain('Your session ended');
});
