/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from './api';
import { DeleteAccountSection } from './delete-account';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

test('deleting the account clears the cache and reaches /login', async () => {
  globalThis.fetch = Object.assign(async () => new Response(null, { status: 204 }), { preconnect: realFetch.preconnect });
  const client = new QueryClient();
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
  const root = createRootRoute();
  const account = createRoute({ getParentRoute: () => root, path: '/account', component: DeleteAccountSection });
  const login = createRoute({ getParentRoute: () => root, path: '/login', component: () => <p>login</p> });
  const history = createMemoryHistory({ initialEntries: ['/account'] });
  const router = createRouter({ routeTree: root.addChildren([account, login]), history });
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
    const button = (text: string) => [...document.querySelectorAll('button')].find((b) => b.textContent === text);
    await act(async () => button('Delete my account…')?.click());
    const password = document.querySelector<HTMLInputElement>('input[type="password"]');
    if (!password) throw new Error('no password input');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(password, 'correct horse');
      password.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => button('Delete account')?.click());
    for (let i = 0; i < 50 && history.location.pathname !== '/login'; i++) {
      await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
    }
    expect(history.location.pathname).toBe('/login');
    expect(client.getQueryCache().getAll()).toHaveLength(0);
  } finally {
    await act(async () => mounted.unmount());
  }
});
