/// <reference types="bun" />
import { afterEach, expect, test } from 'bun:test';
import { createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router';
import { leaveAfterSignOut } from './auth';

afterEach(() => Reflect.deleteProperty(globalThis, 'document'));

test('sign-out leaves past an unsaved-changes guard that would say Stay', async () => {
  const root = createRootRoute();
  const editor = createRoute({ getParentRoute: () => root, path: '/editor' });
  const login = createRoute({ getParentRoute: () => root, path: '/login' });
  const history = createMemoryHistory({ initialEntries: ['/editor'] });
  const router = createRouter({ routeTree: root.addChildren([editor, login]), history, isServer: false, origin: 'http://admin.test' });
  await router.load();
  // The history consults blockers only where a document exists.
  Object.assign(globalThis, { document: {} });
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
