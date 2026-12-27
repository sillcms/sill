/// <reference types="bun" />
import './test-dom';
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { contentModelQuery } from './content-model';
import { type Entry, entryQuery } from './entries';
import { Route as ReviewRoute } from './routes/_app/entries/$id_.review';
import { EVENT_MODEL } from './test-content-model';

test('the review screen names the entry by its type', async () => {
  const entry: Entry = {
    id: 'e1',
    type: 'event',
    lang: 'en',
    slug: 'go-day',
    title: 'Go day',
    body: [],
    seo: {},
    status: 'draft',
    version: 2,
    translation_status: 'in_progress',
    source_changed: false,
    comments_closed: false,
    excerpt: '',
    translation_group: 'group',
    created_at: '',
    updated_at: '',
  };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(entryQuery('e1').queryKey, entry);
  const { component } = ReviewRoute.options;
  if (!component) throw new Error('the review route has no component');
  const root = createRootRoute();
  const app = createRoute({ getParentRoute: () => root, id: '/_app', component: Outlet });
  // The page finds its route by an id that a file route builds and this path
  // copies, which leaves the parameter named "id_".
  const review = createRoute({
    getParentRoute: () => app,
    path: '/entries/$id_/review',
    parseParams: ({ id_ }) => ({ id_, id: id_ }),
    component,
  });
  const router = createRouter({ routeTree: root.addChildren([app.addChildren([review])]), history: createMemoryHistory({ initialEntries: ['/entries/e1/review'] }) });
  await router.load();
  const host = document.body.appendChild(document.createElement('div'));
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
    expect(host.textContent).toContain('Event · /go-day');
  } finally {
    await act(async () => mounted.unmount());
    host.remove();
  }
});
