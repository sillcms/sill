/// <reference types="bun" />
import { afterEach, expect, test } from 'bun:test';
import { createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router';
import { logout } from './api';
import { leaveAfterSignOut } from './auth';

const realFetch = globalThis.fetch;
const realDocument = Object.getOwnPropertyDescriptor(globalThis, 'document');

afterEach(() => {
  globalThis.fetch = realFetch;
  if (realDocument) Object.defineProperty(globalThis, 'document', realDocument);
  else Reflect.deleteProperty(globalThis, 'document');
});

function fakeSignOutStatus(status: number) {
  globalThis.fetch = Object.assign(
    async () => new Response(JSON.stringify({ detail: 'sign-out failed' }), { status, headers: { 'Content-Type': 'application/json' } }),
    { preconnect: realFetch.preconnect },
  );
}

test('sign-out leaves past an unsaved-changes guard that would say Stay', async () => {
  const root = createRootRoute();
  const editor = createRoute({ getParentRoute: () => root, path: '/editor' });
  const login = createRoute({ getParentRoute: () => root, path: '/login' });
  const history = createMemoryHistory({ initialEntries: ['/editor'] });
  const router = createRouter({ routeTree: root.addChildren([editor, login]), history, isServer: false, origin: 'http://admin.test' });
  await router.load();
  // The history consults blockers only where a document exists; use a stub so
  // the real happy-dom document does not observe the simulated navigation.
  Object.defineProperty(globalThis, 'document', { value: {}, configurable: true, writable: true });
  let asked = 0;
  history.block({
    blockerFn: () => {
      asked++;
      return true; // block: the user chose Stay
    },
  });
  let cleared = false;
  await leaveAfterSignOut((opts) => router.navigate(opts), () => {
    cleared = true;
  });
  expect(asked).toBe(0);
  expect(history.location.pathname).toBe('/login');
  expect(cleared).toBe(true);
});

test('a 401 from DELETE /session means the session is already signed out', async () => {
  fakeSignOutStatus(401);
  await expect(logout()).resolves.toBeUndefined();
});

test('a server failure from DELETE /session stays retryable', async () => {
  fakeSignOutStatus(500);
  await expect(logout()).rejects.toMatchObject({ status: 500 });
});

test('a network failure from DELETE /session stays retryable', async () => {
  globalThis.fetch = Object.assign(
    async () => {
      throw new TypeError('network down');
    },
    { preconnect: realFetch.preconnect },
  );
  await expect(logout()).rejects.toBeInstanceOf(TypeError);
});
