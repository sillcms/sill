/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { renderToStaticMarkup } from 'react-dom/server';
import { boardDraftFilters, boardPublishedFilters, boardReviewFilters } from './board';
import { type Entry, type EntryPage, entryKeys } from './entries';
import { Route as BoardRoute } from './routes/_app/board';

function entry(fields: Partial<Entry>): Entry {
  return {
    id: 'e1',
    type: 'post',
    slug: 'post',
    lang: 'en',
    translation_group: 'g1',
    status: 'draft',
    title: 'Post',
    body: [],
    seo: {},
    created_at: '2026-12-01T09:00:00Z',
    updated_at: '2026-12-01T09:00:00Z',
    version: 1,
    translation_status: 'in_progress',
    source_changed: false,
    excerpt: '',
    ...fields,
  };
}

function page(data: Entry[]): EntryPage {
  return {
    data,
    total: data.length,
    status_counts: { draft: 0, scheduled: 0, published: 0, private: 0, trash: 0 },
    author_counts: [],
    tag_counts: [],
  };
}

async function renderBoard(): Promise<string> {
  const client = new QueryClient();
  client.setQueryData(
    entryKeys.list(boardDraftFilters()),
    page([
      entry({
        id: 'draft-1',
        title: 'Draft item',
        lang: 'en',
        review_state: 'draft',
        editor_name: 'Ed Editor',
        reviewer_name: 'Rev Reviewer',
        due_at: '2026-12-20T10:00:00Z',
      }),
    ]),
  );
  for (const state of ['in_review', 'approved', 'approval_outdated'] as const) {
    client.setQueryData(entryKeys.list(boardReviewFilters(state)), page([]));
  }
  client.setQueryData(
    entryKeys.list(boardReviewFilters('changes_requested')),
    page([
      entry({
        id: 'review-1',
        title: 'Review item',
        lang: 'ar',
        review_state: 'changes_requested',
        editor_name: 'Ed Editor',
        reviewer_name: 'Rev Reviewer',
        due_at: '2026-12-21T10:00:00Z',
      }),
    ]),
  );
  client.setQueryData(
    entryKeys.list(boardPublishedFilters()),
    page([
      entry({
        id: 'published-1',
        title: 'Published item',
        status: 'published',
        published_at: new Date(Date.now() - 24 * 60 * 60 * 1000).toISOString(),
        review_state: 'draft',
        editor_name: 'Ed Editor',
        reviewer_name: 'Rev Reviewer',
        due_at: '2026-12-22T10:00:00Z',
      }),
      entry({
        id: 'published-old',
        title: 'Old published item',
        status: 'published',
        published_at: new Date(Date.now() - 8 * 24 * 60 * 60 * 1000).toISOString(),
        review_state: 'draft',
      }),
    ]),
  );
  const component = BoardRoute.options.component;
  if (!component) throw new Error('the board route has no component');
  const root = createRootRoute();
  const pageRoute = createRoute({ getParentRoute: () => root, path: '/board', component });
  const router = createRouter({
    routeTree: root.addChildren([pageRoute]),
    history: createMemoryHistory({ initialEntries: ['/board'] }),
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

test('the board has Draft, In review and Published columns with entry assignment details', async () => {
  const html = await renderBoard();
  expect(html).toContain('>Draft</h2>');
  expect(html).toContain('>In review</h2>');
  expect(html).toContain('>Published</h2>');
  expect(html).not.toContain('Ideas');
  expect(html).not.toContain('settings card');
  for (const text of ['Draft item', 'Review item', 'Published item', 'Ed Editor', 'Rev Reviewer', 'Due date']) {
    expect(html).toContain(text);
  }
  expect(html).toContain('EN');
  expect(html).toContain('AR');
  expect(html).toContain('Changes requested');
  expect(html).toContain('Move Draft item to In review');
  expect(html).not.toContain('Move Review item to In review');
  expect(html).not.toContain('Old published item');
});
