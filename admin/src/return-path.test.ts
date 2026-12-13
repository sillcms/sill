/// <reference types="bun" />
import { QueryClient } from '@tanstack/react-query';
import { afterEach, describe, expect, test } from 'bun:test';
import { createMemoryHistory, createRouter } from '@tanstack/react-router';
import { z } from 'zod';
import { finishSignIn } from './auth';
import { loginSearch, returnPathParam, safeReturnPath } from './return-path';
import { routeTree } from './routeTree.gen';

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
    for (const login of ['/login?redirect=/entries', '/login/', '/LOGIN', '/Login//', '/%6cogin', '/%6Cogin/?x=1']) {
      expect(safeReturnPath(login)).toBe('/');
    }
    expect(safeReturnPath('/login-help')).toBe('/login-help');
    expect(safeReturnPath('/entries/%E0')).toBe('/entries/%E0');
  });

  test('encodes a backslash in the query or hash, which the API refuses raw', () => {
    expect(safeReturnPath('/entries?q=a\\b#x\\y')).toBe('/entries?q=a%5Cb#x%5Cy');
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

test('signed out on /redirects?tab=not-found, the real guard and login route send the editor to sign in and back', async () => {
  let signedIn = false;
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) => {
      const path = new URL(input instanceof Request ? input.url : String(input), 'http://admin.test').pathname;
      if (path === '/api/v1/admin/session' && !signedIn) {
        return new Response(JSON.stringify({ detail: 'unauthorized' }), {
          status: 401,
          headers: { 'Content-Type': 'application/problem+json' },
        });
      }
      const body = path === '/api/v1/admin/session' ? { data: { id: 'u1' } } : { data: [], meta: { total: 0 } };
      return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
    },
    { preconnect: realFetch.preconnect },
  );
  const queryClient = new QueryClient();
  const router = createRouter({
    routeTree,
    context: { queryClient },
    history: createMemoryHistory({ initialEntries: ['/redirects?tab=not-found'] }),
    isServer: false,
    origin: 'http://admin.test',
  });
  await router.load();

  expect(router.state.location.pathname).toBe('/login');
  const { redirect } = z.object({ redirect: returnPathParam }).parse(router.state.location.search);
  expect(redirect).toBe('/redirects?tab=not-found');

  // The step every sign-in route in LoginPage ends with.
  signedIn = true;
  await finishSignIn(queryClient, router.navigate, redirect);
  expect(router.state.location.pathname).toBe('/redirects');
  // The real redirects schema reads the tab and fills in the page.
  expect(router.state.location.search).toEqual({ tab: 'not-found', page: 1 });
});

test('single sign-on that asks for the two-step code returns to the page the server carried through', async () => {
  globalThis.fetch = Object.assign(
    async () => new Response(JSON.stringify({ data: { id: 'u1' } }), { headers: { 'Content-Type': 'application/json' } }),
    { preconnect: realFetch.preconnect },
  );
  const queryClient = new QueryClient();
  // The callback's Location for a two-step sign-in (api/internal/auth/oidc.go OIDCTwoFactorURL).
  const router = createRouter({
    routeTree,
    context: { queryClient },
    history: createMemoryHistory({ initialEntries: ['/login?redirect=%2Fredirects%3Ftab%3Dnot-found&sso=two_factor'] }),
    isServer: false,
    origin: 'http://admin.test',
  });
  await router.load();
  const search = z.object({ sso: z.string(), redirect: returnPathParam }).parse(router.state.location.search);
  expect(search).toEqual({ sso: 'two_factor', redirect: '/redirects?tab=not-found' });

  await finishSignIn(queryClient, router.navigate, search.redirect);
  expect(router.state.location.pathname).toBe('/redirects');
  expect(router.state.location.search).toEqual({ tab: 'not-found', page: 1 });
});
