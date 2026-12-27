/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished, profileFor } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type Profile, sessionQuery } from './api';
import { contentModelQuery } from './content-model';
import { Route as TranslationsRoute } from './routes/_app/translations/index';
import { EVENT_MODEL } from './test-content-model';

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
    expect(host.textContent).toContain('Your role cannot see the translation overview.');
    expect(requested.filter((url) => url.includes('/translations/summary'))).toEqual([]);
  } finally {
    await act(async () => mounted.unmount());
  }
});

// The overview as who sees it. globalThis.fetch has to answer it already.
async function mountOverview(who: Profile, path: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, who);
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  const { component, validateSearch } = TranslationsRoute.options;
  if (!component) throw new Error('the translations route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, id: '/_app', component: Outlet });
  const overview = createRoute({ getParentRoute: () => page, path: '/translations/', validateSearch, component });
  const router = createRouter({ routeTree: root.addChildren([page.addChildren([overview])]), history: createMemoryHistory({ initialEntries: [path] }) });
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
  await act(async () => new Promise((resolve) => setTimeout(resolve, 20)));
  return { host, unmount: () => act(async () => mounted.unmount()) };
}

test('the overview names each group by its type and filters by every type the code declares', async () => {
  const requested: URL[] = [];
  const group = (type: string) => ({
    translation_group: type,
    type,
    languages: [{ lang: 'en', name: 'English', entry_exists: true, entry_id: `${type}1`, title: type, type, status: 'draft' }],
  });
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) => {
      const url = new URL(String(input), 'http://localhost');
      requested.push(url);
      if (url.pathname.endsWith('/translations/summary')) {
        return Response.json({ data: [{ lang: 'en', done: 0, total: 3, not_started: 0, source_changed: 0, in_progress: 0, needs_review: 0 }] });
      }
      return Response.json({ data: [group('post'), group('event'), group('person')] });
    },
    { preconnect: realFetch.preconnect },
  );
  const { host, unmount } = await mountOverview(profileFor('administrator'), '/translations?type=event');
  try {
    expect([...host.querySelectorAll('.tl-entry-meta')].map((el) => el.textContent)).toEqual(['Post', 'Event', 'Person']);
    expect(requested.find((url) => url.pathname.endsWith('/translations'))?.searchParams.get('type')).toBe('event');
    expect(host.querySelector('[aria-label="Translation filters"]')?.textContent).toContain('Events');
  } finally {
    await unmount();
  }
});

test('the overview starts a translation only for people who may create entries', async () => {
  const languages = [
    { lang: 'en', name: 'English', entry_exists: true, entry_id: 'e1', title: 'Home', type: 'page', status: 'published' },
    { lang: 'fr', name: 'French', entry_exists: false },
  ];
  const progress = { done: 0, total: 1, not_started: 1, source_changed: 0, in_progress: 0, needs_review: 0 };
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) =>
      Response.json({
        data: new URL(String(input), 'http://localhost').pathname.endsWith('/summary')
          ? [{ lang: 'en', ...progress }, { lang: 'fr', ...progress }]
          : [{ translation_group: 'g1', type: 'page', languages }],
      }),
    { preconnect: realFetch.preconnect },
  );
  const reviewer = ['entries:read', 'entries:edit_own', 'entries:edit_any'];
  for (const [capabilities, offered] of [[[...reviewer, 'entries:create'], 1], [reviewer, 0]] as const) {
    const { host, unmount } = await mountOverview({ ...profileFor('desk'), capabilities: [...capabilities] }, '/translations');
    try {
      expect(host.querySelector('.tl-cell-missing')?.textContent).toContain('Missing');
      expect(host.querySelectorAll('[aria-label="Translate into French"]')).toHaveLength(offered);
    } finally {
      await unmount();
    }
  }
});
