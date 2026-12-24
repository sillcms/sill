/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { renderToStaticMarkup } from 'react-dom/server';
import { ApiError } from './api';
import { RouteError } from './route-error';

const realSetInterval = window.setInterval;
const cleanups: (() => void)[] = [];
afterEach(() => {
  for (const c of cleanups.splice(0)) c();
  Object.assign(window, { setInterval: realSetInterval });
});

function routerWithLoader(loader: () => unknown) {
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/entries', loader });
  return createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/entries'] }),
    // On the server the router renders the error component itself; a
    // client render needs an error boundary, which static markup lacks.
    isServer: true,
    origin: 'http://admin.test',
    defaultErrorComponent: RouteError,
  });
}

test('a loader that throws shows the error screen with Retry', async () => {
  const router = routerWithLoader(() => {
    throw new Error('relation "secret_table" does not exist');
  });
  await router.load();
  const html = renderToStaticMarkup(<RouterProvider router={router} />);
  expect(html).toContain('role="alert"');
  expect(html).toContain('This page could not be loaded.');
  expect(html).toContain('>Retry<');
  // A plain error's message can carry internal detail.
  expect(html).not.toContain('secret_table');
});

test('an API error shows its Problem detail', async () => {
  const router = routerWithLoader(() => {
    throw new ApiError(403, 'You cannot edit redirects.');
  });
  await router.load();
  const html = renderToStaticMarkup(<RouterProvider router={router} />);
  expect(html).toContain('You cannot edit redirects.');
  expect(html).toContain('>Retry<');
});

// open renders /entries in a page whose repeating timers run only through tick.
async function open(loader: () => unknown) {
  const ticks = new Set<() => void>();
  Object.assign(window, {
    setInterval: (fn: () => void) => {
      ticks.add(fn);
      return 0;
    },
  });
  const root = createRootRoute();
  const entries = createRoute({ getParentRoute: () => root, path: '/entries', loader, component: () => <p>The entries</p> });
  const router = createRouter({
    routeTree: root.addChildren([entries]),
    history: createMemoryHistory({ initialEntries: ['/entries'] }),
    defaultErrorComponent: RouteError,
  });
  const host = document.body.appendChild(document.createElement('div'));
  const page = createRoot(host, { onCaughtError: () => {} });
  cleanups.push(() => {
    act(() => page.unmount());
    host.remove();
  });
  const settle = (run: () => void) =>
    act(async () => {
      run();
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
  await settle(() => page.render(<RouterProvider router={router} />));
  return { host, ticks, tick: () => settle(() => ticks.forEach((fn) => fn())) };
}

test('a page opened while a backup is restored loads by itself when the restore ends', async () => {
  let restoring = true;
  const { host, tick } = await open(() => {
    if (restoring) throw new ApiError(503, 'a backup is being restored; try again when it finishes');
    return null;
  });
  expect(host.textContent).toContain('a backup is being restored');
  await tick();
  expect(host.textContent).toContain('a backup is being restored');
  restoring = false;
  await tick();
  expect(host.textContent).toBe('The entries');
});

test('any other error waits for Retry', async () => {
  const { host, ticks } = await open(() => {
    throw new ApiError(403, 'You cannot edit redirects.');
  });
  expect(host.textContent).toContain('You cannot edit redirects.');
  expect(ticks.size).toBe(0);
});
