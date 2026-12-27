/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { renderToStaticMarkup } from 'react-dom/server';
import { boardDraftFilters, boardPublishedFilters, boardReviewFilters } from './board';
import { type Entry, type EntryPage, entryKeys } from './entries';
import { Route as BoardRoute } from './routes/_app/board';

const realFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = realFetch;
});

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
    comments_closed: false,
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
    category_counts: [],
  };
}

function draftEntries(): Entry[] {
  return [
    entry({
      id: 'draft-1',
      title: 'Draft item',
      lang: 'en',
      review_state: 'draft',
      editor_name: 'Ed Editor',
      reviewer_name: 'Rev Reviewer',
      due_at: '2026-12-20T10:00:00Z',
    }),
  ];
}

function publishedEntries(): Entry[] {
  return [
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
      id: 'published-draft',
      title: 'Published item with changes',
      status: 'published',
      has_draft: true,
      published_at: new Date(Date.now() - 2 * 24 * 60 * 60 * 1000).toISOString(),
      review_state: 'draft',
    }),
    entry({
      id: 'published-old',
      title: 'Old published item',
      status: 'published',
      published_at: new Date(Date.now() - 8 * 24 * 60 * 60 * 1000).toISOString(),
      review_state: 'draft',
    }),
  ];
}

function seedBoard(client: QueryClient, drafts = draftEntries(), published = publishedEntries()) {
  client.setQueryData(entryKeys.list(boardDraftFilters()), page(drafts));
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
  client.setQueryData(entryKeys.list(boardPublishedFilters()), page(published));
}

function boardRouter(component: NonNullable<typeof BoardRoute.options.component>, isServer = true) {
  const root = createRootRoute();
  const pageRoute = createRoute({ getParentRoute: () => root, path: '/board', component });
  return createRouter({
    routeTree: root.addChildren([pageRoute]),
    history: createMemoryHistory({ initialEntries: ['/board'] }),
    isServer,
    origin: 'http://admin.test',
  });
}

async function renderBoard(): Promise<string> {
  const client = new QueryClient();
  seedBoard(client);
  const component = BoardRoute.options.component;
  if (!component) throw new Error('the board route has no component');
  const router = boardRouter(component);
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

test('the Published column separates published entries from entries with draft changes', async () => {
  const html = await renderBoard();
  expect(html).toContain('ui-badge-ok">Published</span>');
  expect(html).toContain('ui-badge-info">Draft changes</span>');
});

function json(body: unknown): Response {
  return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
}

async function tick() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

async function waitFor(check: () => boolean, what: string) {
  for (let i = 0; i < 30; i++) {
    if (check()) return;
    await tick();
  }
  throw new Error(`timed out waiting for ${what}`);
}

test('the move button sends the picked reviewer and refetches the board', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const draft = entry({ id: 'draft-1', title: 'Draft item', review_state: 'draft' });
  const published = entry({
    id: 'published-1',
    title: 'Published item',
    status: 'published',
    published_at: new Date(Date.now() - 24 * 60 * 60 * 1000).toISOString(),
    review_state: 'draft',
  });
  seedBoard(client, [draft], [published]);
  const entryRequests: string[] = [];
  const reviewBodies: unknown[] = [];
  let submitted = false;
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request, init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname === '/api/v1/admin/users') {
        return json({ data: [{ id: 'reviewer-1', name: 'Rev Reviewer' }] });
      }
      if (url.pathname === '/api/v1/admin/entries/draft-1/review' && init?.method === 'POST') {
        submitted = true;
        reviewBodies.push(JSON.parse(String(init.body)));
        return json({ data: { review_state: 'in_review' } });
      }
      if (url.pathname === '/api/v1/admin/entries') {
        entryRequests.push(url.search.slice(1));
        const reviewState = url.searchParams.get('review_state');
        if (url.searchParams.get('status') === 'draft') return json(page(submitted ? [] : [draft]));
        if (url.searchParams.get('status') === 'published') return json(page([published]));
        if (reviewState === 'in_review') {
          return json(
            page(
              submitted
                ? [{ ...draft, review_state: 'in_review' as const, reviewer_id: 'reviewer-1', reviewer_name: 'Rev Reviewer' }]
                : [],
            ),
          );
        }
        return json(page([]));
      }
      throw new Error(`unexpected request ${url.pathname}`);
    },
    { preconnect: realFetch.preconnect },
  );

  const component = BoardRoute.options.component;
  if (!component) throw new Error('the board route has no component');
  const router = boardRouter(component, false);
  await router.load();
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  try {
    await act(async () => {
      root.render(
        <QueryClientProvider client={client}>
          <RouterProvider router={router} />
        </QueryClientProvider>,
      );
    });

    const move = host.querySelector<HTMLButtonElement>('button[aria-label="Move Draft item to In review"]');
    if (!move) throw new Error('the move button is missing');
    await act(async () => move.click());
    await waitFor(() => document.body.textContent?.includes('Find a reviewer') === true, 'the reviewer dialog');
    await waitFor(
      () =>
        Array.from(document.querySelectorAll<HTMLElement>('[role="radio"]')).some((radio) =>
          radio.parentElement?.textContent?.includes('Rev Reviewer'),
        ),
      'the reviewer choices',
    );
    const reviewer = Array.from(document.querySelectorAll<HTMLElement>('[role="radio"]')).find((radio) =>
      radio.parentElement?.textContent?.includes('Rev Reviewer'),
    );
    if (!reviewer) throw new Error('the reviewer choice is missing');
    await act(async () => reviewer.click());
    const send = Array.from(document.querySelectorAll<HTMLButtonElement>('button[type="submit"]')).find(
      (button) => button.textContent === 'Send for review',
    );
    if (!send) throw new Error('the send button is missing');
    await act(async () => send.click());
    await waitFor(() => reviewBodies.length === 1, 'the review request');
    await waitFor(() => entryRequests.length >= 6, 'the board refetch');

    expect(reviewBodies).toEqual([{ reviewer_id: 'reviewer-1' }]);
    expect(document.body.innerHTML).toContain('ui-badge-vio">In review</span>');
    expect(document.body.innerHTML).toContain('ui-badge-ok">Published</span>');
    expect([...new Set(entryRequests)].sort()).toEqual(
      [
        'limit=100&offset=0&status=draft&sort=-updated_at&review_state=draft',
        'limit=100&offset=0&sort=-updated_at&review_state=in_review',
        'limit=100&offset=0&sort=-updated_at&review_state=changes_requested',
        'limit=100&offset=0&sort=-updated_at&review_state=approved',
        'limit=100&offset=0&sort=-updated_at&review_state=approval_outdated',
        'limit=100&offset=0&status=published&sort=-publish_date&review_state=draft',
      ].sort(),
    );
  } finally {
    await act(async () => root.unmount());
    host.remove();
  }
});
