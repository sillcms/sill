/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { type Profile, sessionQuery } from './api';
import { type CacheStats, homeKeys, type MyAssignments } from './home';
import { Route as HomeRoute } from './routes/_app/index';
import { ContentLanguage } from './shell/Shell';

function profile(role: Profile['role']): Profile {
  return {
    id: 'u1',
    email: 'a@example.com',
    name: 'Admin',
    role,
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
    capabilities: capabilitiesFor(role),
    edits_own_published: editsOwnPublished(role),
  };
}

function assignments(): MyAssignments {
  return {
    overdue_drafts: [
      {
        id: 'e1',
        type: 'post',
        lang: 'he',
        title: 'כותרת בעברית',
        status: 'draft',
        due_at: '2026-01-01T10:00:00Z',
      },
    ],
    due_this_week: [],
    reviews_waiting: [
      { id: 'r1', type: 'post', lang: 'en', title: 'Review me', status: 'draft', submitted_at: '2026-01-02T10:00:00Z' },
    ],
    missing_alt: { count: 0, items: [] },
  };
}

// Authors get no numbers.
const noRequests = { hit_rate: null };

async function renderHome(role: Profile['role'], waiting?: MyAssignments, cache?: Partial<CacheStats>, hasHomepage = true): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profile(role));
  client.setQueryData(homeKeys.setup(), { items: [], complete: true, dismissed: false, has_homepage: hasHomepage });
  client.setQueryData(homeKeys.live(), { live: null, latest_failed: null });
  client.setQueryData(homeKeys.assignments(), waiting ?? assignments());
  client.setQueryData(homeKeys.pipeline('en'), {
    lang: 'en',
    drafts: 1,
    overdue: 0,
    scheduled: 0,
    published_this_week: 3,
    in_review: 4,
    changes_requested: 2,
    by_agent: { 'Claude bot': 5 },
  });
  client.setQueryData(homeKeys.metrics(), { days: 7, total: { current: 0, previous: 0 }, languages: [] });
  client.setQueryData(homeKeys.cacheStats(), { hours: 168, current: noRequests, previous: noRequests, page_cache: 'on', ...cache });
  client.setQueryData(homeKeys.health(), { checks: [] });
  const component = HomeRoute.options.component;
  if (!component) throw new Error('the home route has no component');
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
    isServer: true,
    origin: 'http://admin.test',
  });
  await router.load();
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <ContentLanguage.Provider value="en">
        <RouterProvider router={router} />
      </ContentLanguage.Provider>
    </QueryClientProvider>,
  );
}

test('an administrator sees the live site card and Hebrew entry titles keep their direction', async () => {
  const html = await renderHome('administrator');
  expect(html).toContain('Live site');
  expect(html).toContain('No publish has run yet.');
  expect(html).toContain('dir="auto" lang="he"');
  expect(html).toContain('כותרת בעברית');
});

test('an editor sees the live site card and an author does not', async () => {
  expect(await renderHome('editor')).toContain('Live site');
  const html = await renderHome('author');
  expect(html).not.toContain('Live site');
  expect(html).not.toContain('Could not load the live site state');
  expect(html).toContain('Needs you');
});

test('Needs you lists the reviews waiting on the user', async () => {
  const html = await renderHome('editor');
  expect(html).toContain('Reviews waiting');
  expect(html).toContain('Review me');
});

test('the pipeline shows review counts and drafts per agent', async () => {
  const html = await renderHome('administrator');
  expect(html).toContain('In review');
  expect(html).toContain('Changes requested');
  expect(html).toContain('Agent drafts');
  expect(html).toContain('Claude bot');
});

test('a list at the 20-entry cap shows 20+ instead of a total', async () => {
  const data = assignments();
  data.reviews_waiting = Array.from({ length: 21 }, (_, i) => ({
    id: `r${i}`,
    type: 'post' as const,
    lang: 'en',
    title: `Review ${i}`,
    status: 'draft' as const,
    submitted_at: '2026-01-02T10:00:00Z',
  }));
  const html = await renderHome('editor', data);
  expect(html).toContain('20+');
  expect(html).not.toContain('>21<');
});

test('Metrics shows the page cache hit rate of both weeks and what a CDN hides', async () => {
  const counted = { hits: 0, misses: 0, hit_rate: null };
  const html = await renderHome('editor', undefined, {
    current: { hits: 92, misses: 8, hit_rate: 0.92 },
    previous: { hits: 1, misses: 1, hit_rate: 0.5 },
  });
  expect(html).toContain('Page cache hit rate');
  expect(html).toContain('>92%<');
  expect(html).toContain('50% in the previous 7 days');
  expect(html).toContain('pages the CDN answers itself never reach Sill');
  expect(await renderHome('editor', undefined, { current: { hits: 0, misses: 3, hit_rate: 0 }, previous: counted })).toContain(
    'No page requests in the previous 7 days',
  );
});

test('without a hit rate, Metrics says why there is none', async () => {
  const counted = { hits: 0, misses: 0, hit_rate: null };
  const fresh = await renderHome('editor', undefined, { current: counted, previous: counted });
  expect(fresh).toContain('No page requests reached Sill in the last 7 days.');
  // Without integrations:read there is no rate at all.
  expect(await renderHome('author')).toContain('Available to people who can see integrations.');
  expect(fresh).toContain('pages the CDN answers itself never reach Sill');
  expect(await renderHome('author', undefined, { page_cache: 'static' })).toContain('this site does not use the page cache');
  const off = await renderHome('author', undefined, { page_cache: 'off' });
  expect(off).toContain('The page cache is turned off on the server.');
  expect(off).not.toContain('0%');
});

test('an administrator without a homepage sees the notice and one with a homepage does not', async () => {
  const html = await renderHome('administrator', undefined, undefined, false);
  expect(html).toContain('Your site has no homepage yet.');
  expect(html).toContain('Choose a homepage');
  expect(html).toContain('href="/settings"');
  expect(html).not.toContain('Visitors see your latest posts.');
  expect(await renderHome('administrator')).not.toContain('Your site has no homepage yet.');
});

test('an editor does not see the homepage notice', async () => {
  expect(await renderHome('editor', undefined, undefined, false)).not.toContain('Your site has no homepage yet.');
});
