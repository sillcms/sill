/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { type QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { createMemoryHistory, createRootRouteWithContext, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { useAdminEvents } from './admin-events';
import { api } from './api';
import { NetworkBlockedPage } from './NetworkBlockedPage';
import { networkBlock } from './network-block';
import { createQueryClient } from './query-client';
import { RouteError } from './route-error';
import { toastManager } from './toast';

const realFetch = globalThis.fetch;
let streams: FakeEventSource[] = [];
class FakeEventSource {
  static CLOSED = 2;
  closed = false;
  readyState = 1;
  onError = () => {};
  constructor() {
    streams.push(this);
  }
  addEventListener(type: string, handler: () => void) {
    const before = this.onError;
    if (type === 'error') this.onError = () => (before(), handler());
  }
  // What the browser does after an answer other than 200.
  refuse() {
    this.readyState = 2;
    this.onError();
  }
  close() {
    this.closed = true;
  }
}
Object.assign(globalThis, { EventSource: FakeEventSource });

const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const cleanup of cleanups.splice(0)) await cleanup();
  networkBlock.clear();
  streams = [];
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

// The API as someone outside or inside the allowed networks sees it.
function fakeApi(outside: boolean) {
  const state: { outside: boolean; address: string; down: boolean; gateway?: 'gateway_required' | 'gateway_unavailable' | undefined } = { outside, address: '192.0.2.44', down: false };
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0]) => {
      if (state.down) throw new TypeError('no connection');
      if (state.gateway) return Response.json({ detail: 'refused', code: state.gateway }, { status: state.gateway === 'gateway_required' ? 403 : 503 });
      if (state.outside) {
        return Response.json({ detail: 'your network is not allowed', code: 'network_not_allowed', address: state.address }, { status: 403 });
      }
      return Response.json({ data: String(input).endsWith('/note') ? 'saved note' : {} });
    },
    { preconnect: realFetch.preconnect },
  );
  return state;
}

function Editor() {
  useAdminEvents();
  const note = useQuery({ queryKey: ['note'], queryFn: async () => (await api<{ data: string }>('/note')).data, retry: false });
  return note.data === undefined ? <p>No data</p> : <input aria-label="Note" defaultValue={note.data} />;
}

async function mount({ guarded = false } = {}) {
  const queryClient = createQueryClient();
  const root = createRootRouteWithContext<{ queryClient: QueryClient }>()();
  const page = createRoute({
    getParentRoute: () => root,
    path: '/',
    beforeLoad: async () => {
      if (guarded) await api('/session');
    },
    component: Editor,
  });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
    context: { queryClient },
    defaultErrorComponent: RouteError,
    origin: 'http://localhost',
  });
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  cleanups.push(() => act(async () => mounted.unmount()));
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
        <NetworkBlockedPage router={router} />
      </QueryClientProvider>,
    );
  });
  return queryClient;
}

const text = () => document.body.textContent ?? '';
const note = () => document.querySelector<HTMLInputElement>('input[aria-label="Note"]');
const blockedPage = () => document.querySelector<HTMLElement>('[role="alertdialog"]');
async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 100 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${text()}`);
}
async function press(label: string) {
  const found = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no button ${label}: ${text()}`);
  await act(async () => found.click());
}

test('opening the admin from outside shows what to do and the address Sill sees, and the page loads after connecting', async () => {
  const server = fakeApi(true);
  await mount({ guarded: true });
  await until(() => blockedPage() !== null, 'the page');
  expect(blockedPage()?.textContent).toContain('Connect to your company network');
  expect(blockedPage()?.textContent).toContain('192.0.2.44');

  server.outside = false;
  await press('Try again');
  await until(() => blockedPage() === null && note()?.value === 'saved note', 'the admin');
});

test('leaving the network while working keeps the unsaved text, and raises no message', async () => {
  const server = fakeApi(false);
  const added: unknown[] = [];
  const add = toastManager.add.bind(toastManager);
  toastManager.add = (toast) => {
    added.push(toast);
    return add(toast);
  };
  const queryClient = await mount();
  await until(() => note() !== null, 'the note');
  const field = note();
  if (!field) throw new Error('no note');
  field.value = 'typed, not saved';
  field.focus();

  server.outside = true;
  await act(async () => {
    await queryClient.invalidateQueries({ queryKey: ['note'] });
    await queryClient
      .getMutationCache()
      .build(queryClient, { mutationFn: () => api('/note', { method: 'PUT' }) })
      .execute(undefined)
      .catch(() => {});
  });
  toastManager.add = add;
  await until(() => blockedPage() !== null, 'the page');
  await until(() => document.activeElement?.textContent === 'Try again', 'the focus on the page');
  expect(note()).toBe(field);
  expect(added).toEqual([]);

  server.outside = false;
  await press('Try again');
  await until(() => blockedPage() === null, 'the admin');
  expect(note()).toBe(field);
  expect(field.value).toBe('typed, not saved');
  await until(() => document.activeElement === field, 'the focus where it was');
});

test('trying again from outside says so and shows the new address', async () => {
  const server = fakeApi(true);
  await mount();
  await until(() => blockedPage() !== null, 'the page');
  server.address = '198.51.100.9';
  await press('Try again');
  await until(() => text().includes('198.51.100.9'), 'the new address');
  expect(blockedPage()?.querySelector('[role="alert"]')?.textContent).toBe('This address is not allowed either.');

  server.address = '198.51.100.9';
  await press('Try again');
  await until(() => text().includes('Still not allowed.'), 'the answer');

  server.down = true;
  await press('Try again');
  await until(() => text().includes('Could not reach the server.'), 'the failure');
  expect(blockedPage()).not.toBeNull();
});

test('the live updates stop while blocked and start again afterwards', async () => {
  const server = fakeApi(false);
  const queryClient = await mount();
  await until(() => note() !== null, 'the note');
  expect(streams.map((s) => s.closed)).toEqual([false]);
  server.outside = true;
  await act(async () => queryClient.invalidateQueries({ queryKey: ['note'] }));
  await until(() => blockedPage() !== null, 'the page');
  expect(streams.map((s) => s.closed)).toEqual([true]);
  server.outside = false;
  await press('Try again');
  await until(() => streams.length === 2, 'a new stream');
  expect(streams.map((s) => s.closed)).toEqual([true, false]);
});

test('live updates refused outside the networks show the page, also when nothing else is asked', async () => {
  const server = fakeApi(false);
  await mount();
  await until(() => note() !== null, 'the note');
  server.outside = true;
  await act(async () => streams[0]?.refuse());
  await until(() => blockedPage() !== null, 'the page');
  server.outside = false;
  await press('Try again');
  await until(() => streams.length === 2, 'a new stream');
});

test('a request that did not come through the company gateway asks for the company sign-in, not for a VPN', async () => {
  const server = fakeApi(false);
  const queryClient = await mount();
  await until(() => note() !== null, 'the note');
  const field = note();
  server.gateway = 'gateway_required';
  await act(async () => queryClient.invalidateQueries({ queryKey: ['note'] }));
  await until(() => blockedPage() !== null, 'the page');
  expect(blockedPage()?.textContent).toContain("Open the admin through your company's sign-in");
  expect(blockedPage()?.textContent).not.toMatch(/VPN|network|Your address/);
  expect(note()).toBe(field);

  await press('Try again');
  await until(() => text().includes("This request didn't come through your company's sign-in either."), 'the answer');

  server.gateway = undefined;
  await press('Try again');
  await until(() => blockedPage() === null, 'the admin');
  expect(note()).toBe(field);
});

test('a gateway that cannot be checked says that it is not the person, and covers the page until it can', async () => {
  const server = fakeApi(false);
  server.gateway = 'gateway_unavailable';
  await mount({ guarded: true });
  await until(() => blockedPage() !== null, 'the page');
  expect(blockedPage()?.textContent).toContain("Sill can't check your company's sign-in");
  expect(blockedPage()?.textContent).toContain('Nothing is wrong with your account.');
  server.gateway = undefined;
  await press('Try again');
  await until(() => blockedPage() === null && note()?.value === 'saved note', 'the admin');
});

test('the page follows the newest refusal: first the network, then the gateway', async () => {
  const server = fakeApi(true);
  await mount();
  await until(() => text().includes('Connect to your company network'), 'the page about the network');
  server.outside = false;
  server.gateway = 'gateway_required';
  await press('Try again');
  await until(() => text().includes("Open the admin through your company's sign-in"), 'the page about the gateway');
  expect(blockedPage()?.querySelector('[role="alert"]')?.textContent).toBe('');
});
