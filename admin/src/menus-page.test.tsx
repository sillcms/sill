/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { type Menu, menuKeys } from './menus';
import { Route as MenusRoute } from './routes/_app/menus/index';

const menu = (id: string, lang: string): Menu => ({
  id,
  name: 'Footer',
  description: '',
  location: 'footer',
  lang,
  items: [],
  updated_at: '2026-12-11T10:00:00Z',
});

test('two menus with the same name get action buttons named by language (#346)', async () => {
  const client = new QueryClient();
  client.setQueryData(menuKeys.lists(), [
    menu('0f6c1c33-6d8e-4b8e-9a51-6a3c0d2f1b11', 'en'),
    menu('0f6c1c33-6d8e-4b8e-9a51-6a3c0d2f1b12', 'he'),
  ]);
  client.setQueryData(['languages'], []);
  const component = MenusRoute.options.component;
  if (!component) throw new Error('the menus route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/menus', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/menus'] }),
    isServer: true,
    origin: 'http://admin.test',
  });
  await router.load();
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  expect(html).toContain('aria-label="Actions for Footer (en)"');
  expect(html).toContain('aria-label="Actions for Footer (he)"');
  expect(html).not.toContain('aria-label="Actions for Footer"');
});
