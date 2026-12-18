/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from './api';
import { Route as TranslationsRoute } from './routes/_app/translations/index';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

test('an author sees the translations notice without a request the API would refuse', async () => {
  const requested: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) => {
      requested.push(String(input));
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, {
    id: 'u1',
    email: 'a@example.com',
    name: 'Person',
    role: 'author',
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
    capabilities: capabilitiesFor('author'),
    edits_own_published: editsOwnPublished('author'),
  });
  const component = TranslationsRoute.options.component;
  if (!component) throw new Error('the translations route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }) });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  try {
    await act(async () => {
      mounted.render(
        <QueryClientProvider client={client}>
          <RouterProvider router={router} />
        </QueryClientProvider>,
      );
    });
    await act(async () => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(host.textContent).toContain('The translation overview is for editors and administrators.');
    expect(requested.filter((url) => url.includes('/translations/summary'))).toEqual([]);
  } finally {
    await act(async () => mounted.unmount());
  }
});
