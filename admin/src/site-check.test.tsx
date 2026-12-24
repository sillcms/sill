/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider, useRouterState } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { z } from 'zod';
import type { Profile } from './api';
import { contentModelQuery } from './content-model';
import { entriesToFix, type SeoCheckCode, type SeoCheckReport, seoCheckCodes, seoCheckKeys, seoCheckPath, seoCheckQuery } from './seo-check';
import { keepWithinFilter, lastPage, SiteCheckSection } from './site-check';
import { EVENT_MODEL } from './test-content-model';

function profile(role: Profile['role'], capabilities = capabilitiesFor(role)): Profile {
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
    capabilities,
    edits_own_published: editsOwnPublished(role),
  };
}

function report(extra: Partial<SeoCheckReport> = {}): SeoCheckReport {
  const summary: Record<string, number> = {};
  for (const code of seoCheckCodes) summary[code] = 0;
  return { data: [], total: 0, checked: 3, summary, ...extra };
}

const ENTRY = '11111111-1111-4111-8111-111111111111';

async function render(me: Profile, data: SeoCheckReport | undefined, flag?: SeoCheckCode, page = 1): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  if (data) client.setQueryData(seoCheckQuery({ flag, page }).queryKey, data);
  const root = createRootRoute();
  const view = createRoute({
    getParentRoute: () => root,
    path: '/settings/agents',
    component: () => <SiteCheckSection me={me} flag={flag} page={page} />,
  });
  const router = createRouter({
    routeTree: root.addChildren([view]),
    history: createMemoryHistory({ initialEntries: ['/settings/agents'] }),
    isServer: true,
    origin: 'http://admin.test',
  });
  await router.load();
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}

test('one entry missing its description is counted, listed and linked to its SEO tab', async () => {
  const summary = report().summary;
  summary.seo_description_missing = 1;
  const html = await render(
    profile('administrator'),
    report({
      total: 1,
      summary,
      data: [{ id: ENTRY, title: 'Winter menu', lang: 'en', type: 'post', flags: [{ code: 'seo_description_missing' }] }],
    }),
  );
  expect(html).toContain('1 entry to fix');
  expect(html).toContain('Description missing');
  expect(html).toContain(`href="/entries/${ENTRY}?tab=seo"`);
  expect(html).toContain('Winter menu');
  expect(html).not.toContain('Nothing to fix');
  // Only flags with entries get a filter, besides All problems.
  expect(html).toContain('href="/settings/agents?flag=seo_description_missing&amp;page=1"');
  expect(html).not.toContain('flag=share_image_missing');
});

test('each entry is named by its own type', async () => {
  const row = (type: string) => ({ id: ENTRY.replace('1', String(type.length)), title: type, lang: 'en', type, flags: [{ code: 'seo_description_missing' as const }] });
  const html = await render(profile('administrator'), report({ total: 3, data: [row('post'), row('event'), row('person')] }));
  expect([...html.matchAll(/data-label="Type">([^<]*)</g)].map((m) => m[1])).toEqual(['Post', 'Event', 'Person']);
});

test('with nothing flagged the section says Nothing to fix', async () => {
  const html = await render(profile('administrator'), report());
  expect(html).toContain('0 entries to fix');
  expect(html).toContain('Nothing to fix');
});

test('a filter marks its problem as current and names it in the headline', async () => {
  const summary = report().summary;
  summary.share_image_missing = 2;
  const html = await render(profile('editor'), report({ total: 2, summary }), 'share_image_missing');
  expect(html).toContain('2 entries with “Share image missing”');
  expect(html).toContain('aria-current="true" href="/settings/agents?flag=share_image_missing&amp;page=1"');
});

test('more than one page of entries shows the pager', async () => {
  const html = await render(profile('administrator'), report({ total: 30 }), undefined, 2);
  expect(html).toContain('aria-label="Pagination"');
  expect(html).toContain('aria-label="Page 2"');
});

test('an author is told the check covers only their entries', async () => {
  const html = await render(profile('author'), report());
  expect(html).toContain('of yours');
});

test('a user without entries:read sees an explanation and no table', async () => {
  const me = profile('administrator', capabilitiesFor('administrator').filter((c) => c !== 'entries:read'));
  const html = await render(me, undefined);
  expect(html).toContain('may not read entries');
  expect(html).not.toContain('<table');
});

test('the request pages by offset and sends the flag', () => {
  expect(seoCheckPath({ flag: undefined, page: 1 })).toBe('/seo-check?limit=25&offset=0');
  expect(seoCheckPath({ flag: 'share_image_missing', page: 3 })).toBe('/seo-check?limit=25&offset=50&flag=share_image_missing');
  expect(entriesToFix(2)).toBe('2 entries to fix');
});

test('a page past the last one is not called Nothing to fix and keeps the pager', async () => {
  const html = await render(profile('administrator'), report({ total: 25, data: [] }), undefined, 2);
  expect(html).not.toContain('Nothing to fix');
  expect(html).toContain('25 entries to fix');
  expect(lastPage(25)).toBe(1);
  expect(lastPage(26)).toBe(2);
  expect(lastPage(0)).toBe(1);
});

test('previous rows are kept while paging in one filter, never across filters', () => {
  const old = report({ total: 3 });
  const key = (flag: SeoCheckCode | undefined) => seoCheckQuery({ flag, page: 1 }).queryKey;
  expect(keepWithinFilter(undefined)(old, { queryKey: key(undefined) })).toBe(old);
  expect(keepWithinFilter('share_image_missing')(old, { queryKey: key(undefined) })).toBeUndefined();
  expect(keepWithinFilter(undefined)(undefined, undefined)).toBeUndefined();
});

async function settle(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 1)));
    if (check()) return;
  }
  throw new Error(`timed out waiting for ${what}`);
}

const clientSearch = z.object({
  flag: z.enum(seoCheckCodes).optional().catch(undefined),
  page: z.number().int().positive().default(1).catch(1),
});

async function renderClient(total: number) {
  const flag: SeoCheckCode = 'share_image_missing';
  const client = new QueryClient();
  client.setQueryDefaults(seoCheckKeys.all, { staleTime: Infinity });
  const summary = report().summary;
  summary[flag] = total;
  client.setQueryData(seoCheckQuery({ flag: 'seo_description_missing', page: 1 }).queryKey, report());
  client.setQueryData(seoCheckQuery({ flag, page: 1 }).queryKey, report({ total, summary }));
  client.setQueryData(seoCheckQuery({ flag, page: 2 }).queryKey, report({ total, summary }));
  const root = createRootRoute();
  function ClientComponent() {
    const search = useRouterState({ select: (state) => clientSearch.parse(state.location.search) });
    return <SiteCheckSection me={profile('administrator')} flag={search.flag} page={search.page} />;
  }
  const view = createRoute({
    getParentRoute: () => root,
    path: '/settings/agents',
    validateSearch: clientSearch,
    component: ClientComponent,
  });
  const history = createMemoryHistory({
    initialEntries: ['/settings/agents?flag=seo_description_missing&page=1', `/settings/agents?flag=${flag}&page=2`],
    initialIndex: 1,
  });
  const router = createRouter({ routeTree: root.addChildren([view]), history, origin: 'http://admin.test' });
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
  await act(async () => router.load());
  return {
    router,
    settle: (check: () => boolean, what: string) => settle(check, what),
    unmount: async () => {
      await act(async () => mounted.unmount());
      host.remove();
    },
  };
}

for (const total of [25, 0]) {
  test(`a filtered page past the end is replaced with page 1 and Back skips it (total ${total})`, async () => {
    const page = await renderClient(total);
    try {
      await page.settle(
        () => page.router.state.location.search.page === 1,
        'the out-of-range page to be replaced',
      );
      expect(page.router.state.location.search).toMatchObject({ flag: 'share_image_missing', page: 1 });
      expect(page.router.history.length).toBe(2);
      await act(async () => page.router.history.back());
      await page.settle(
        () => page.router.state.location.search.flag === 'seo_description_missing',
        'Back to reach the preceding location',
      );
      expect(page.router.state.location.search).toMatchObject({ flag: 'seo_description_missing', page: 1 });
    } finally {
      await page.unmount();
    }
  });
}
