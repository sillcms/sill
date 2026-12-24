/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider, useBlocker } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from '../api';
import { RouteError } from '../route-error';
import { SettingsLayout } from '../settings-layout';
import { holder } from '../test-capabilities';
import { Shell } from './Shell';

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
const real = { fetch: globalThis.fetch, matchMedia: window.matchMedia, animate: Element.prototype.animate, eventSource: Object.getOwnPropertyDescriptor(globalThis, 'EventSource') };
const cleanups: (() => Promise<void>)[] = [];

// Each fade as "<element>: <text on screen when it started>".
let fades: string[] = [];
let reducedMotion = false;

beforeEach(() => {
  fades = [];
  reducedMotion = false;
  globalThis.fetch = Object.assign(async () => Response.json({}, { status: 503 }), { preconnect: real.fetch.preconnect });
  Object.defineProperty(globalThis, 'EventSource', { configurable: true, value: class { addEventListener() {} close() {} } });
  window.matchMedia = (query) => {
    const list = real.matchMedia.call(window, query);
    Object.defineProperty(list, 'matches', { value: reducedMotion && query.includes('prefers-reduced-motion') });
    return list;
  };
  Element.prototype.animate = function (...args) {
    fades.push(`${this.className}: ${document.querySelector('main h1, main [role=alert] p')?.textContent}`);
    return real.animate.apply(this, args);
  };
});

afterEach(async () => {
  for (const cleanup of cleanups.splice(0)) await cleanup();
  globalThis.fetch = real.fetch;
  window.matchMedia = real.matchMedia;
  Element.prototype.animate = real.animate;
  if (real.eventSource) Object.defineProperty(globalThis, 'EventSource', real.eventSource);
  else Reflect.deleteProperty(globalThis, 'EventSource');
});

function Dirty() {
  useBlocker({ shouldBlockFn: () => true, enableBeforeUnload: false, withResolver: true });
  return <h1>Unsaved</h1>;
}

async function open(at: string) {
  const root = createRootRoute({
    component: () => (
      <Shell user={user}>
        <Outlet />
      </Shell>
    ),
  });
  let finishSlow = () => {};
  const slow = new Promise<void>((resolve) => {
    finishSlow = resolve;
  });
  const screen = (path: string, title: string, loader?: () => unknown) =>
    createRoute({ getParentRoute: () => root, path, component: () => <h1>{title}</h1>, ...(loader && { loader }) });
  const router = createRouter({
    routeTree: root.addChildren([
      screen('/entries', 'Entries'),
      screen('/media', 'Media'),
      screen('/slow', 'Slow', () => slow),
      screen('/broken', 'Broken', () => {
        throw new Error('no answer');
      }),
      createRoute({ getParentRoute: () => root, path: '/dirty', component: Dirty }),
      createRoute({ getParentRoute: () => root, path: '/settings', component: () => <SettingsLayout active="general"><h1>General</h1></SettingsLayout> }),
      createRoute({ getParentRoute: () => root, path: '/settings/languages', component: () => <SettingsLayout active="languages"><h1>Languages</h1></SettingsLayout> }),
    ]),
    history: createMemoryHistory({ initialEntries: [at] }),
    defaultErrorComponent: RouteError,
  });
  const settle = (run: () => void) =>
    act(async () => {
      run();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
  const host = document.body.appendChild(document.createElement('div'));
  const page = createRoot(host, { onCaughtError: () => {} });
  cleanups.push(async () => {
    await act(async () => page.unmount());
    host.remove();
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(sessionQuery.queryKey, user);
  await settle(() =>
    page.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  );
  return {
    title: () => host.querySelector('main h1')?.textContent,
    go: (href: string) => settle(() => router.history.push(href)),
    back: () => settle(() => router.history.back()),
    finishSlow: () => settle(() => finishSlow()),
  };
}

test('a new screen fades in once, with its own content, and Back fades the earlier one', async () => {
  const { go, back, title } = await open('/entries');
  expect(fades).toEqual([]);
  await go('/media');
  expect(fades.splice(0)).toEqual(['shell-page: Media']);
  await back();
  expect(title()).toBe('Entries');
  expect(fades).toEqual(['shell-page: Entries']);
});

test('a filter, tab or page of the same screen does not fade', async () => {
  const { go } = await open('/entries');
  await go('/entries?type=page&page=2');
  await go('/entries?type=page&page=2#row');
  expect(fades).toEqual([]);
});

test('a slow screen fades when it has loaded, and not at all once another was asked for', async () => {
  const { go, finishSlow, title } = await open('/entries');
  await go('/slow');
  expect(title()).toBe('Entries');
  expect(fades).toEqual([]);
  await go('/media');
  await finishSlow();
  expect(title()).toBe('Media');
  expect(fades.splice(0)).toEqual(['shell-page: Media']);
  await go('/slow');
  expect(fades).toEqual(['shell-page: Slow']);
});

test('the error view of a screen that failed to load fades in like a screen', async () => {
  const { go } = await open('/entries');
  await go('/broken');
  expect(fades).toEqual(['shell-page: This page could not be loaded.']);
});

test('a navigation stopped by unsaved changes leaves the screen as it is', async () => {
  const { go, title } = await open('/dirty');
  await go('/media');
  expect(title()).toBe('Unsaved');
  expect(fades).toEqual([]);
});

test('the settings section menu stays still while its section fades', async () => {
  const { go } = await open('/settings');
  await go('/settings/languages');
  expect(fades).toEqual(['st-content: Languages']);
});

test('nothing fades with reduced motion', async () => {
  reducedMotion = true;
  const { go, title } = await open('/entries');
  await go('/media');
  expect(title()).toBe('Media');
  expect(fades).toEqual([]);
});
