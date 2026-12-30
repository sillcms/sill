/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import { homeKeys } from './home';
import { Route as HomeRoute } from './routes/_app/index';
import { ContentLanguage } from './shell/Shell';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

test('a failed dismiss tells the user and leaves the checklist for another try', async () => {
  globalThis.fetch = Object.assign(async () => Response.json({ detail: 'boom' }, { status: 500 }), { preconnect: realFetch.preconnect });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(sessionQuery.queryKey, {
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
    capabilities: capabilitiesFor('administrator'),
    edits_own_published: editsOwnPublished('administrator'),
  } satisfies Profile);
  client.setQueryData(homeKeys.setup(), {
    items: [{ key: 'invite', done: false, link: null }],
    complete: false,
    dismissed: false,
    has_homepage: true,
  });
  const component = HomeRoute.options.component;
  if (!component) throw new Error('the home route has no component');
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
          <ContentLanguage.Provider value="en">
            <RouterProvider router={router} />
          </ContentLanguage.Provider>
        </QueryClientProvider>,
      );
    });
    const dismiss = [...host.querySelectorAll('button')].find((b) => b.textContent === 'Dismiss');
    if (!dismiss) throw new Error('no Dismiss button');
    await act(async () => dismiss.click());
    for (let i = 0; i < 50 && !host.textContent?.includes('Could not dismiss'); i++) {
      await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
    }
    expect(host.textContent).toContain('Could not dismiss the checklist');
    expect(host.textContent).toContain('Finish setting up your site');
    expect([...host.querySelectorAll('button')].find((b) => b.textContent === 'Dismiss')?.disabled).toBe(false);
  } finally {
    await act(async () => mounted.unmount());
  }
});
