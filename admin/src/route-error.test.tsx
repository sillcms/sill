/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { ApiError } from './api';
import { RouteError } from './route-error';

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
