/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterAll, beforeAll, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import { type Redirect, redirectCountsQuery, redirectListQuery } from './redirects';
import { routeTree } from './routeTree.gen';

// The route tree mounts the shell, which opens the admin event stream.
class SilentEventSource {
  addEventListener() {}
  close() {}
}
const realEventSource = globalThis.EventSource;
beforeAll(() => {
  Object.assign(globalThis, { EventSource: SilentEventSource });
});
afterAll(() => {
  Object.assign(globalThis, { EventSource: realEventSource });
});

const editor: Profile = {
  id: 'u1',
  email: 'a@example.com',
  name: 'Ed',
  role: 'editor',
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
  capabilities: capabilitiesFor('editor'),
  edits_own_published: editsOwnPublished('editor'),
};

function redirect(source: string, onlyWhenMissing: boolean): Redirect {
  return {
    id: source,
    source_path: source,
    target: '/new/',
    status: 301,
    match_kind: 'exact',
    params: [],
    entry_id: null,
    only_when_missing: onlyWhenMissing,
    created_by: null,
    created_by_name: null,
    hits_30d: 0,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
  };
}

test('an imported redirect says it applies only where no page exists', async () => {
  const realFetch = globalThis.fetch;
  globalThis.fetch = Object.assign(async () => Response.json({ detail: 'not found' }, { status: 404 }), { preconnect: realFetch.preconnect });
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  client.setQueryData(sessionQuery.queryKey, editor);
  client.setQueryData(redirectCountsQuery.queryKey, { redirects: 2, not_found_new: 0 });
  // The screen keys the list by its whole search, the tab included.
  const search = { tab: 'redirects', page: 1 };
  client.setQueryData(redirectListQuery(search).queryKey, {
    data: [redirect('/imported/', true), redirect('/typed/', false)],
    totals: { total: 2, all: 2, exact: 2, pattern: 0 },
  });
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: ['/redirects'] }),
    context: { queryClient: client },
    origin: 'http://localhost',
  });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  });
  try {
    const notes = [...host.querySelectorAll('tbody tr')].map((tr) => tr.querySelector('.pg-sub')?.textContent);
    expect(notes).toEqual(['Exact · imported: applies only while this address has no page', 'Exact']);
  } finally {
    await act(async () => mounted.unmount());
    globalThis.fetch = realFetch;
  }
});
