/// <reference types="bun" />
import { QueryClient } from '@tanstack/react-query';
import { afterEach, describe, expect, test } from 'bun:test';
import { createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router';
import { z } from 'zod';
import { requireSession } from './auth';
import { loginSearch, returnPathParam, safeReturnPath } from './return-path';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

describe('safeReturnPath', () => {
  test('keeps an admin path with its search and hash', () => {
    expect(safeReturnPath('/redirects?tab=404')).toBe('/redirects?tab=404');
    expect(safeReturnPath('/entries/e1#seo')).toBe('/entries/e1#seo');
  });

  test('falls back to / for anything that leaves the admin', () => {
    for (const bad of [
      undefined,
      42,
      '',
      'entries',
      'https://evil.example',
      'javascript:alert(1)',
      '//evil',
      '//evil.example/entries',
      '/\\evil.example/entries',
      '/\\evil.example',
      '/\t/evil.example',
      '/.//evil',
      '/%2e//evil',
      '/a/..//evil',
    ]) {
      expect(safeReturnPath(bad)).toBe('/');
    }
  });

  test('refuses the login page so sign-in never loops', () => {
    expect(safeReturnPath('/login?redirect=/entries')).toBe('/');
    expect(safeReturnPath('/login-help')).toBe('/login-help');
  });
});

test('loginSearch leaves the dashboard out of the URL', () => {
  expect(loginSearch('/redirects?tab=404')).toEqual({ redirect: '/redirects?tab=404' });
  expect(loginSearch('/')).toEqual({});
  expect(loginSearch('//evil')).toEqual({});
});

test('returnPathParam checks a typed or shared login URL', () => {
  const search = z.object({ redirect: returnPathParam });
  expect(search.parse({ redirect: '/media' })).toEqual({ redirect: '/media' });
  expect(search.parse({ redirect: '/\\evil.example' })).toEqual({ redirect: '/' });
  expect(search.parse({ redirect: 42 })).toEqual({ redirect: undefined });
  expect(search.parse({})).toEqual({ redirect: undefined });
});

test('signed out on /redirects?tab=404, the guard sends the editor to login and sign-in lands back there', async () => {
  globalThis.fetch = Object.assign(
    async () =>
      new Response(JSON.stringify({ detail: 'unauthorized' }), {
        status: 401,
        headers: { 'Content-Type': 'application/problem+json' },
      }),
    { preconnect: realFetch.preconnect },
  );
  const queryClient = new QueryClient();
  const root = createRootRoute();
  const app = createRoute({
    getParentRoute: () => root,
    id: '_app',
    beforeLoad: ({ location }) => requireSession(queryClient, location.href),
  });
  const redirects = createRoute({ getParentRoute: () => app, path: '/redirects' });
  const login = createRoute({
    getParentRoute: () => root,
    path: '/login',
    validateSearch: z.object({ redirect: returnPathParam }),
  });
  const history = createMemoryHistory({ initialEntries: ['/redirects?tab=404'] });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([redirects]), login]),
    history,
    isServer: false,
    origin: 'http://admin.test',
  });
  await router.load();

  expect(router.state.location.pathname).toBe('/login');
  const { redirect } = router.state.location.search as { redirect?: string };
  expect(redirect).toBe('/redirects?tab=404');

  // What LoginPage does after a successful sign-in.
  globalThis.fetch = Object.assign(
    async () => new Response(JSON.stringify({ data: { id: 'u1' } }), { headers: { 'Content-Type': 'application/json' } }),
    { preconnect: realFetch.preconnect },
  );
  await router.navigate({ href: redirect ?? '/' });
  expect(router.state.location.href).toBe('/redirects?tab=404');
});
