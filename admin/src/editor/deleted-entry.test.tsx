/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from '../api';
import { contentModelQuery } from '../content-model';
import { type Entry, entryQuery } from '../entries';
import { siteQuery } from '../nav';
import { preferencesQuery } from '../preferences';
import { createQueryClient } from '../query-client';
import { Route as EntryRoute } from '../routes/_app/entries/$id';
import { SlotContext } from '../shell/Shell';
import { profileFor } from '../test-capabilities';
import { EVENT_MODEL } from '../test-content-model';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const entry: Entry = {
  id: 'e1',
  type: 'event',
  slug: 'meetup',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Meetup',
  body: [],
  seo: {},
  fields: { venue: 'Hall', seats: 40 },
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
};

const wait = (ms: number) => act(async () => new Promise((resolve) => setTimeout(resolve, ms)));
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;

test('an entry that somebody else deletes keeps its unsaved text on screen, also when a later read fails', async () => {
  let status = 404;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0]) =>
      /\/entries\/e1$/.test(new URL(String(input), 'http://localhost').pathname)
        ? Response.json({ status, detail: 'no' }, { status })
        : Response.json({ data: [], total: 0 }),
    { preconnect: realFetch.preconnect },
  );
  const client = createQueryClient();
  client.setDefaultOptions({ queries: { retry: false } });
  client.setQueryData(sessionQuery.queryKey, profileFor('editor'));
  client.setQueryData(preferencesQuery.queryKey, {});
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }] });
  client.setQueryData(entryQuery('e1').queryKey, entry);
  // The deletion is not known when the editor opens.
  client.setQueryDefaults(entryQuery('e1').queryKey, { refetchOnMount: false });

  const { component } = EntryRoute.options;
  if (!component) throw new Error('the entry route has no component');
  const root = createRootRoute();
  const app = createRoute({ getParentRoute: () => root, id: '/_app', component: Outlet });
  const page = createRoute({ getParentRoute: () => app, path: '/entries/$id', component });
  const router = createRouter({
    routeTree: root.addChildren([app.addChildren([page])]),
    history: createMemoryHistory({ initialEntries: ['/entries/e1'] }),
    origin: 'http://localhost',
  });
  await router.load();
  const slots = Object.fromEntries(['lead', 'crumb', 'status', 'action'].map((name) => [name, document.body.appendChild(document.createElement('div'))]));
  const mounted = createRoot(document.body.appendChild(document.createElement('div')));
  const venue = () => document.querySelector<HTMLInputElement>('#field-venue');
  try {
    await act(async () =>
      mounted.render(
        <QueryClientProvider client={client}>
          <SlotContext.Provider value={slots}>
            <RouterProvider router={router} />
          </SlotContext.Provider>
        </QueryClientProvider>,
      ),
    );
    await wait(40);
    const input = venue();
    if (!input) throw new Error('no venue field');
    await act(async () => {
      input.value = 'Garden, not saved yet';
      if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue('Hall');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    for (const answer of [404, 500]) {
      status = answer;
      await act(async () => client.refetchQueries({ queryKey: entryQuery('e1').queryKey, exact: true }));
      await wait(20);
      expect(client.getQueryState(entryQuery('e1').queryKey)?.error).toMatchObject({ status: answer });
      expect(venue()?.value).toBe('Garden, not saved yet');
    }
  } finally {
    await act(async () => mounted.unmount());
  }
});
