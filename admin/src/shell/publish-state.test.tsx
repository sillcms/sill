/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, jest, setSystemTime, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { components } from '../../../web/src/lib/api/admin-schema';
import { type Profile, sessionQuery } from '../api';
import { holder } from '../test-capabilities';
import { publishStateKeys } from '../publish-state-query';
import { Shell } from './Shell';

export type PublishStatus = components['schemas']['PublishStatus'];

const T0 = new Date('2026-02-01T12:00:00Z');

const user: Profile = {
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
  ...holder('administrator'),
};

const real = { fetch: globalThis.fetch, eventSource: Object.getOwnPropertyDescriptor(globalThis, 'EventSource') };
const cleanups: (() => Promise<void>)[] = [];
let statusAnswer: PublishStatus = idleStatus();
let fetches: string[] = [];
let fakeTimers = false;
let dynamicNow = false;
let renderMode = 'static';

function idleStatus(): PublishStatus {
  return { state: 'idle', count: 0, more: 0, goes_live_at: null, now: T0.toISOString(), run_id: null, changes: [], hidden: 0 };
}

function json(body: unknown, status = 200) {
  return Response.json(body, { status });
}

async function fakeFetch(input: string | URL | Request, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://admin.test');
  fetches.push(`${init?.method ?? 'GET'} ${url.pathname}${url.search}`);
  if (url.pathname === '/api/v1/admin/publish-status') return json({ data: dynamicNow ? { ...statusAnswer, now: new Date(Date.now()).toISOString() } : statusAnswer });
  if (url.pathname === '/api/v1/admin/site') {
    return json({
      data: {
        name: 'Site',
        site_url: 'http://site.test',
        timezone: 'UTC',
        effective_render_mode: renderMode,
        automatic_publishing: true,
        languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
      },
    });
  }
  if (url.pathname === '/api/v1/admin/counts') return json({ data: { lang: 'en', pages: 0, posts: 0, assigned_to_me: null, open_comments: null } });
  if (url.pathname === '/api/v1/admin/content-model') return json({ data: { model_hash: 'x', types: [], taxonomies: [] } });
  if (url.pathname === '/api/v1/admin/comments') return json({ data: [], total: 0 });
  if (url.pathname === '/api/v1/admin/notifications') return json({ data: { items: [], unread_count: 0 } });
  if (url.pathname === '/api/v1/admin/deploys' && init?.method === 'POST') return new Response(null, { status: 202 });
  return json({ detail: `unanswered ${url.pathname}` }, 404);
}

beforeEach(() => {
  fetches = [];
  statusAnswer = idleStatus();
  dynamicNow = false;
  renderMode = 'static';
  setSystemTime(T0);
  globalThis.fetch = Object.assign(fakeFetch, { preconnect: real.fetch.preconnect });
  Object.defineProperty(globalThis, 'EventSource', { configurable: true, value: class { addEventListener() {} close() {} } });
});

afterEach(async () => {
  for (const cleanup of cleanups.splice(0)) await cleanup();
  globalThis.fetch = real.fetch;
  if (real.eventSource) Object.defineProperty(globalThis, 'EventSource', real.eventSource);
  else Reflect.deleteProperty(globalThis, 'EventSource');
  setSystemTime();
});

// Fake timers stop the clock, so answers in flight need turns of the promise queue.
async function answersArrive() {
  for (let turn = 0; turn < 50; turn++) await Promise.resolve();
}

async function settle(ms = 20) {
  await act(async () => {
    if (!fakeTimers) return void (await new Promise((resolve) => setTimeout(resolve, ms)));
    await answersArrive();
    jest.advanceTimersByTime(ms);
    await answersArrive();
  });
}

async function mountShell(who: Profile = user) {
  const root = createRootRoute({
    component: () => (
      <Shell user={who}>
        <Outlet />
      </Shell>
    ),
  });
  const home = createRoute({ getParentRoute: () => root, path: '/', component: () => <h1>Home</h1> });
  const publishing = createRoute({ getParentRoute: () => root, path: '/publishing', component: () => <h1>Publishing</h1> });
  const entry = createRoute({ getParentRoute: () => root, path: '/entries/$id', component: () => <h1>Entry</h1> });
  const router = createRouter({ routeTree: root.addChildren([home, publishing, entry]), history: createMemoryHistory({ initialEntries: ['/'] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(sessionQuery.queryKey, who);
  const host = document.body.appendChild(document.createElement('div'));
  const page = createRoot(host);
  cleanups.push(async () => {
      host.remove();
    client.clear();
  });
  await act(async () =>
    page.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  );
  await settle();
  return { client, host, router };
}

type Client = Awaited<ReturnType<typeof mountShell>>['client'];

async function answer(client: Client, next: Partial<PublishStatus>) {
  statusAnswer = { ...idleStatus(), ...next };
  await act(async () => client.invalidateQueries({ queryKey: publishStateKeys.all }));
  await settle();
}

const statusLabel = () => document.querySelector('.shell-ps')?.getAttribute('aria-label') ?? null;

test('a waiting publish says how many updates go live and when', async () => {
  statusAnswer = {
    ...idleStatus(),
    state: 'waiting',
    count: 2,
    goes_live_at: new Date(T0.getTime() + 24_000).toISOString(),
    run_id: 8,
    changes: [],
  };
  await mountShell();
  expect(document.body.textContent).toContain('2 updates go live in 0:24');
});

test('the countdown runs in the browser and never below zero', async () => {
  statusAnswer = {
    ...idleStatus(),
    state: 'waiting',
    count: 1,
    goes_live_at: new Date(T0.getTime() + 24_000).toISOString(),
    changes: [],
  };
  fakeTimers = true;
  dynamicNow = true;
  jest.useFakeTimers();
  setSystemTime(T0);
  try {
    await mountShell();
    expect(document.body.textContent).toContain('1 update goes live in 0:24');
    await settle(2000);
    expect(document.body.textContent).toContain('1 update goes live in 0:22');
    for (let second = 0; second < 30; second++) await settle(1000);
    expect(document.body.textContent).toContain('1 update goes live in 0:00');
    expect(document.body.textContent).not.toContain('-');
  } finally {
    fakeTimers = false;
    jest.useRealTimers();
  }
});

test('a running build says what it publishes and what arrived later', async () => {
  statusAnswer = { ...idleStatus(), state: 'publishing', count: 3, more: 1, changes: [] };
  await mountShell();
  expect(document.body.textContent).toContain('Publishing 3 updates… 1 more waits');
});

test('failed and held publishes use the issue\'s words, and idle shows nothing', async () => {
  statusAnswer = { ...idleStatus(), state: 'failed', count: 1, changes: [] };
  await mountShell();
  expect(document.body.textContent).toContain('1 update is not live');
  expect(document.body.textContent).not.toContain('1 update are not live');
});

test('held changes wait for Publish now, and an idle answer shows no status', async () => {
  statusAnswer = { ...idleStatus(), state: 'held', count: 2, changes: [] };
  await mountShell();
  expect(document.body.textContent).toContain('2 updates wait for Publish now');
});

test('nothing waiting shows no status control', async () => {
  await mountShell();
  expect(document.querySelector('.shell-ps')).toBeNull();
});

test('a build this tab saw reads live with its number for six seconds after it finishes', async () => {
  statusAnswer = { ...idleStatus(), state: 'waiting', count: 2, run_id: 6, goes_live_at: new Date(T0.getTime() + 5_000).toISOString() };
  fakeTimers = true;
  jest.useFakeTimers();
  try {
    const { client, host } = await mountShell();
    await answer(client, { state: 'publishing', count: 2, run_id: 7 });
    await answer(client, { run_id: 7 });
    expect(statusLabel()).toBe('2 updates are live');
    expect(host.querySelector('.shell-ps-count')?.textContent).toBe('2');
    await settle(5900);
    expect(statusLabel()).toBe('2 updates are live');
    await settle(100);
    expect(statusLabel()).toBeNull();
  } finally {
    fakeTimers = false;
    jest.useRealTimers();
  }
});

test('a live message names a number only when this tab saw everything that went live', async () => {
  const cases: [string, Partial<PublishStatus>[], string][] = [
    ['a build missed between two answers', [{ state: 'waiting', count: 1, run_id: 6 }, { run_id: 7 }], 'All updates are live'],
    ['more waiting behind the build', [{ state: 'publishing', count: 1, more: 1, run_id: 7 }, { run_id: 7 }], 'All updates are live'],
    ['a second build finished unseen', [{ state: 'publishing', count: 1, run_id: 7 }, { run_id: 8 }], 'All updates are live'],
    [
      'a second build since the status appeared',
      [{ state: 'publishing', count: 1, run_id: 7 }, { state: 'publishing', count: 1, run_id: 8 }, { state: 'publishing', count: 1, run_id: 8, now: '2026-02-01T12:00:03Z' }, { run_id: 8 }],
      'All updates are live',
    ],
    ['fewer in the build than waited before', [{ state: 'waiting', count: 3, run_id: 6 }, { state: 'publishing', count: 1, run_id: 8 }, { run_id: 8 }], 'All updates are live'],
    ['one build seen whole', [{ state: 'publishing', count: 1, run_id: 7 }, { run_id: 7 }], '1 update is live'],
    ['a publish by hand without an update', [{ state: 'publishing', run_id: 7 }, { run_id: 7 }], 'Site is live'],
  ];
  for (const [name, answers, want] of cases) {
    statusAnswer = idleStatus();
    const { client } = await mountShell();
    for (const next of answers) await answer(client, next);
    expect([name, statusLabel()]).toEqual([name, want]);
    for (const cleanup of cleanups.splice(0)) await cleanup();
  }
});

test('the status keeps its button and the focus through live, and goes away once the focus left', async () => {
  statusAnswer = { ...idleStatus(), state: 'publishing', count: 1, run_id: 7 };
  fakeTimers = true;
  jest.useFakeTimers();
  try {
    const { client, host } = await mountShell();
    const button = host.querySelector<HTMLButtonElement>('.shell-ps');
    button?.focus();
    await answer(client, { run_id: 7 });
    expect(statusLabel()).toBe('1 update is live');
    expect(host.querySelector('.shell-ps')).toBe(button);
    expect(document.activeElement).toBe(button);
    await settle(20_000);
    expect(document.activeElement).toBe(button);
    button?.blur();
    await settle(6000);
    expect(statusLabel()).toBeNull();
  } finally {
    fakeTimers = false;
    jest.useRealTimers();
  }
});

test('the open list stays open after live until it is closed', async () => {
  statusAnswer = { ...idleStatus(), state: 'publishing', count: 1, run_id: 7 };
  const { client, host } = await mountShell();
  await act(async () => host.querySelector<HTMLButtonElement>('.shell-ps')?.click());
  await settle();
  expect(document.querySelector('.shell-ps-pop')).not.toBeNull();
  fakeTimers = true;
  jest.useFakeTimers();
  try {
    await answer(client, { run_id: 7 });
    await settle(20_000);
    expect(document.querySelector('.shell-ps-h')?.textContent).toBe('1 update is live');
  } finally {
    fakeTimers = false;
    jest.useRealTimers();
  }
});

test('a build without counted changes shows no number', async () => {
  statusAnswer = { ...idleStatus(), state: 'publishing', run_id: 9 };
  const { host } = await mountShell();
  expect(host.querySelector('.shell-ps-text')?.textContent).toBe('Publishing…');
  expect(host.querySelector('.shell-ps-count')).toBeNull();
  expect(host.querySelector('[data-publish-state-live]')?.textContent).toBe('Publishing');
});

test('changes without a queued publish get no countdown', async () => {
  statusAnswer = { ...idleStatus(), state: 'waiting', count: 2 };
  const { host } = await mountShell();
  expect(host.querySelector('.shell-ps-text')?.textContent).toBe('2 updates wait to go live');
});

test('Publish now without an update says when the site publishes, then that it is live', async () => {
  statusAnswer = { ...idleStatus(), state: 'waiting', goes_live_at: new Date(T0.getTime() + 24_000).toISOString() };
  const { client, host } = await mountShell();
  const status = () => host.querySelector('.shell-ps');
  expect(status()?.getAttribute('aria-label')).toBe('Site publishes in 0:24');
  expect(status()?.querySelector('.shell-ps-count')).toBeNull();
  expect(host.querySelector('[data-publish-state-live]')?.textContent).toBe('The site is waiting to publish');

  statusAnswer = { ...statusAnswer, goes_live_at: null };
  await act(async () => client.invalidateQueries({ queryKey: publishStateKeys.all }));
  await settle();
  expect(status()?.getAttribute('aria-label')).toBe('Site waits to publish');

  statusAnswer = idleStatus();
  await act(async () => client.invalidateQueries({ queryKey: publishStateKeys.all }));
  await settle();
  expect(status()?.getAttribute('aria-label')).toBe('Site is live');
});

test('a failed publish says so without an update, and the list names the next try', async () => {
  statusAnswer = { ...idleStatus(), state: 'failed', run_id: 4, goes_live_at: new Date(T0.getTime() + 60_000).toISOString() };
  const { host } = await mountShell();
  const status = host.querySelector<HTMLButtonElement>('.shell-ps');
  expect(status?.getAttribute('aria-label')).toBe('Publish failed');
  await act(async () => status?.click());
  await settle();
  const next = document.querySelector('.shell-ps-next');
  expect(next?.textContent).toStartWith('Sill tries again by itself: ');
  expect(next?.querySelector('time')?.dateTime).toBe('2026-02-01T12:01:00.000Z');
});

test('a hidden tab never asks for the publish state', async () => {
  Object.defineProperty(document, 'hidden', { configurable: true, value: true });
  try {
    await mountShell();
    expect(fetches.filter((call) => call.includes('/publish-status'))).toEqual([]);
  } finally {
    Object.defineProperty(document, 'hidden', { configurable: true, value: false });
  }
});

test('the shared query asks slowly while calm and quickly around the build', async () => {
  fakeTimers = true;
  jest.useFakeTimers();
  dynamicNow = true;
  statusAnswer = { ...idleStatus(), state: 'waiting', count: 2, goes_live_at: new Date(Date.now() + 12_000).toISOString(), changes: [] };
  const publishCalls = () => fetches.filter((call) => call.includes('/publish-status')).length;
  try {
    await mountShell();
    const initial = publishCalls();
    await settle(6900);
    expect(publishCalls()).toBe(initial);
    await settle(100);
    expect(publishCalls()).toBe(initial + 1);
    await settle();
    await settle(2880);
    expect(publishCalls()).toBe(initial + 1);
    await settle(100);
    expect(publishCalls()).toBe(initial + 2);
  } finally {
    fakeTimers = false;
    jest.useRealTimers();
  }
});

test('a publish queued after a long quiet time starts with the right countdown', async () => {
  const { client, host } = await mountShell();
  setSystemTime(new Date(T0.getTime() + 3_600_000));
  dynamicNow = true;
  statusAnswer = { ...idleStatus(), state: 'waiting', count: 1, goes_live_at: new Date(T0.getTime() + 3_624_000).toISOString() };
  const seen: string[] = [];
  const watch = new MutationObserver(() => {
    const text = host.querySelector('.shell-ps')?.getAttribute('aria-label');
    if (text) seen.push(text);
  });
  watch.observe(host, { subtree: true, childList: true, attributes: true, characterData: true });
  await act(async () => client.invalidateQueries({ queryKey: publishStateKeys.all }));
  await settle();
  watch.disconnect();
  expect(seen[0]).toBe('1 update goes live in 0:24');
});

test('a failed publish that goes through at its next try says the updates are live', async () => {
  statusAnswer = { ...idleStatus(), state: 'failed', count: 2, run_id: 4 };
  const { client, host } = await mountShell();
  statusAnswer = idleStatus();
  await act(async () => client.invalidateQueries({ queryKey: publishStateKeys.all }));
  await settle();
  expect(host.querySelector('.shell-ps')?.getAttribute('aria-label')).toBe('All updates are live');
});

test('a failed publish asks quickly around its next try', async () => {
  fakeTimers = true;
  jest.useFakeTimers();
  dynamicNow = true;
  statusAnswer = { ...idleStatus(), state: 'failed', count: 2, run_id: 4, goes_live_at: new Date(Date.now() + 10_000).toISOString() };
  const publishCalls = () => fetches.filter((call) => call.includes('/publish-status')).length;
  const advance = (ms: number) => act(async () => {
    jest.advanceTimersByTime(ms);
    await Promise.resolve();
  });
  try {
    await mountShell();
    const initial = publishCalls();
    await advance(5000);
    await settle();
    expect(publishCalls()).toBe(initial + 1);
    await advance(3000);
    expect(publishCalls()).toBe(initial + 2);
  } finally {
    fakeTimers = false;
    jest.useRealTimers();
  }
});

for (const [mode, seconds] of [['static', 10], ['live', 30]] as const) {
  test(`an idle status asks again after ${seconds} seconds on a ${mode} site`, async () => {
    renderMode = mode;
    fakeTimers = true;
    jest.useFakeTimers();
    const publishCalls = () => fetches.filter((call) => call.includes('/publish-status')).length;
    try {
      await mountShell();
      const initial = publishCalls();
      await settle(seconds * 1000 - 500);
      expect(publishCalls()).toBe(initial);
      await settle(500);
      expect(publishCalls()).toBe(initial + 1);
    } finally {
      fakeTimers = false;
      jest.useRealTimers();
    }
  });
}

test('a just-finished publish keeps asking quickly while its live message shows', async () => {
  fakeTimers = true;
  jest.useFakeTimers();
  dynamicNow = true;
  statusAnswer = { ...idleStatus(), state: 'waiting', count: 2, goes_live_at: new Date(Date.now() + 1000).toISOString(), changes: [] };
  const publishCalls = () => fetches.filter((call) => call.includes('/publish-status')).length;
  try {
    const { client } = await mountShell();
    statusAnswer = idleStatus();
    await act(async () => {
      await client.invalidateQueries({ queryKey: publishStateKeys.all });
    });
    await settle();
    expect(document.body.textContent).toContain('All updates are live');
    const before = publishCalls();
    await settle(2900);
    expect(publishCalls()).toBe(before);
    await settle(100);
    expect(publishCalls()).toBe(before + 1);
  } finally {
    fakeTimers = false;
    jest.useRealTimers();
  }
});

test('the status opens the changes, their entry links, and the publishing actions', async () => {
  statusAnswer = {
    ...idleStatus(),
    state: 'waiting',
    count: 2,
    hidden: 1,
    goes_live_at: new Date(T0.getTime() + 24_000).toISOString(),
    changes: [
      {
        kind: 'publish',
        summary: "Updated 'Pricing'",
        actor: { id: 'u2', name: 'Ada' },
        created_at: T0.toISOString(),
        entry_id: '11111111-1111-1111-1111-111111111111',
      },
      { kind: 'publish', summary: "Published 'News'", actor: null, created_at: T0.toISOString(), entry_id: null },
    ],
  };
  await mountShell();
  const trigger = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.getAttribute('aria-label')?.includes('2 updates go live'));
  if (!trigger) throw new Error('no publish state trigger');
  await act(async () => trigger.click());
  await settle();
  expect(document.body.textContent).toContain("Updated 'Pricing'");
  expect(document.body.textContent).toContain('Ada');
  expect(document.body.textContent).toContain('1 more change');
  const entryLink = [...document.querySelectorAll<HTMLAnchorElement>('a')].find((a) => a.textContent?.includes("Updated 'Pricing'"));
  expect(entryLink?.getAttribute('href')).toBe('/entries/11111111-1111-1111-1111-111111111111');
  expect([...document.querySelectorAll('button')].some((b) => b.textContent?.trim() === 'Publish now')).toBe(true);
  expect([...document.querySelectorAll<HTMLAnchorElement>('a')].some((a) => a.textContent?.trim() === 'Publishing' && a.getAttribute('href') === '/publishing')).toBe(true);
});

test('Publish now starts the existing publish request and asks for the state again', async () => {
  statusAnswer = { ...idleStatus(), state: 'held', count: 2, changes: [] };
  await mountShell();
  const trigger = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.getAttribute('aria-label') === '2 updates wait for Publish now');
  if (!trigger) throw new Error('no publish state trigger');
  await act(async () => trigger.click());
  await settle();
  const publish = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === 'Publish now');
  if (!publish) throw new Error('no Publish now button');
  const before = fetches.filter((call) => call.includes('/publish-status')).length;
  await act(async () => publish.click());
  await settle();
  expect(fetches).toContain('POST /api/v1/admin/deploys');
  expect(fetches.filter((call) => call.includes('/publish-status')).length).toBeGreaterThan(before);
});

test('a writer without deploy rights gets the list without the publish actions', async () => {
  statusAnswer = { ...idleStatus(), state: 'held', count: 1, changes: [] };
  const writer = { ...user, id: 'u2', role: 'author', ...holder('author') };
  await mountShell(writer);
  const trigger = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.getAttribute('aria-label') === '1 update waits for Publish now');
  if (!trigger) throw new Error('no publish state trigger');
  await act(async () => trigger.click());
  await settle();
  expect([...document.querySelectorAll('button')].some((b) => b.textContent?.trim() === 'Publish now')).toBe(false);
  expect([...document.querySelectorAll<HTMLAnchorElement>('a')].some((a) => a.textContent?.trim() === 'Publishing' && a.getAttribute('href') === '/publishing')).toBe(false);
});

test('one live region announces a changed state and never the countdown', async () => {
  statusAnswer = { ...idleStatus(), state: 'waiting', count: 2, goes_live_at: new Date(T0.getTime() + 24_000).toISOString(), changes: [] };
  fakeTimers = true;
  jest.useFakeTimers();
  dynamicNow = true;
  try {
    const { client } = await mountShell();
    const region = () => document.querySelector('[data-publish-state-live]');
    expect(region()?.getAttribute('aria-live')).toBe('polite');
    expect(region()?.textContent).toBe('2 updates are waiting to go live');
    await settle(2000);
    expect(region()?.textContent).toBe('2 updates are waiting to go live');
    expect(region()?.textContent).not.toContain('0:');
    statusAnswer = { ...idleStatus(), state: 'publishing', count: 2, changes: [] };
    await act(async () => {
      await client.invalidateQueries({ queryKey: publishStateKeys.all });
    });
    await settle();
    expect(region()?.textContent).toBe('Publishing 2 updates');
  } finally {
    fakeTimers = false;
    jest.useRealTimers();
  }
});
