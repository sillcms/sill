/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { onlineManager, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery, type Profile } from './api';
import { type Comment, type CommentState } from './comments';
import { CommentSearch, CommentsModeration } from './comments-page';
import { siteQuery } from './nav';
import { profileFor } from './test-capabilities';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  onlineManager.setOnline(true);
  document.body.innerHTML = '';
});

const ENTRY_ID = '11111111-1111-4111-8111-111111111111';
const commentId = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;

function comment(n: number, state: CommentState = 'pending', extra: Partial<Comment> = {}): Comment {
  return {
    id: commentId(n),
    entry_id: ENTRY_ID,
    name: `Person ${n}`,
    email: `person${n}@example.com`,
    body: `Comment ${n}`,
    state,
    version: 1,
    created_at: '2026-12-01T10:00:00Z',
    updated_at: '2026-12-01T10:00:00Z',
    state_changed_at: '2026-12-01T10:00:00Z',
    entry: { id: ENTRY_ID, type: 'post', slug: 'hello', lang: 'en', title: 'Hello entry', status: 'published' },
    ...extra,
  };
}

type Call = { method: string; url: string; body: string };

async function settle(check: () => boolean, what: string) {
  for (let i = 0; i < 100; i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 1)));
    if (check()) return;
  }
  throw new Error(`timed out waiting for ${what}: ${document.body.textContent?.slice(0, 500) ?? ""}`);
}

function button(text: string): HTMLButtonElement | undefined {
  return [...document.querySelectorAll('button')].find((item) => item.textContent === text);
}

function menuItem(text: string): HTMLElement | undefined {
  return [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((item) => item.textContent === text);
}

async function clickButton(text: string) {
  const target = button(text);
  if (!target) throw new Error(`${text} is not rendered`);
  await act(async () => target.click());
}

async function mountComments({
  start = '/comments',
  role = 'editor',
  rows = [comment(1)],
  before = () => undefined,
  capabilities,
}: {
  start?: string;
  role?: Profile['role'];
  rows?: Comment[];
  capabilities?: string[];
  /** Runs before a request is answered: a promise delays the answer, a Response replaces it. */
  before?: (call: Call) => Promise<void> | Response | undefined;
}) {
  const store = rows.map((row) => structuredClone(row));
  const calls: Call[] = [];
  const problem = (status: number, detail: string) => Response.json({ status, detail }, { status });
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      const url = String(input).replace('/api/v1/admin', '');
      const body = init && typeof init.body === 'string' ? init.body : '';
      calls.push({ method, url, body });
      const early = await before({ method, url, body });
      if (early) return early;
      const [path, queryString] = url.split('?');
      const query = new URLSearchParams(queryString ?? '');
      if (method === 'GET' && path === '/comments') {
        const state = query.get('state') ?? 'pending';
        const email = query.get('email');
        const lang = query.get('lang');
        const entry = query.get('entry_id');
        const filtered = store.filter(
          (row) => row.state === state && (!email || row.email === email) && (!lang || row.entry.lang === lang) && (!entry || row.entry_id === entry),
        );
        const offset = Number(query.get('offset') ?? 0);
        const limit = Number(query.get('limit') ?? 50);
        return Response.json({ data: filtered.slice(offset, offset + limit).map((row) => structuredClone(row)), total: filtered.length });
      }
      if (method === 'GET' && path?.startsWith('/comments/')) {
        const id = decodeURIComponent(path.slice('/comments/'.length));
        const found = store.find((row) => row.id === id);
        return found ? Response.json({ data: structuredClone(found) }) : problem(404, 'not found');
      }
      if (method === 'PATCH' && path?.startsWith('/comments/')) {
        const id = decodeURIComponent(path.slice('/comments/'.length));
        const found = store.find((row) => row.id === id);
        if (!found) return problem(404, 'not found');
        const inputBody = JSON.parse(body);
        if (inputBody.version !== found.version) return problem(409, 'the comment changed');
        found.state = inputBody.state;
        found.version += 1;
        return Response.json({ data: structuredClone(found) });
      }
      if (method === 'POST' && path === '/comments/bulk') {
        const inputBody = JSON.parse(body);
        const stale = inputBody.items.some((item: { id: string; version: number }) => store.find((row) => row.id === item.id)?.version !== item.version);
        if (stale) return problem(409, 'a comment changed');
        for (const item of inputBody.items) {
          const found = store.find((row) => row.id === item.id);
          if (found) {
            found.state = inputBody.state;
            found.version += 1;
          }
        }
        return Response.json({ data: { changed: inputBody.items.length } });
      }
      if (method === 'POST' && path === '/comments/delete-by-email') {
        const inputBody = JSON.parse(body);
        const before = store.length;
        for (let index = store.length - 1; index >= 0; index--) {
          if (store[index]?.email === inputBody.email) store.splice(index, 1);
        }
        return Response.json({ data: { deleted: before - store.length } });
      }
      return problem(404, `unhandled ${method} ${url}`);
    },
    { preconnect: realFetch.preconnect },
  );

  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, { ...profileFor(role), ...(capabilities && { capabilities }) });
  client.setQueryData(siteQuery.queryKey, {
    name: 'Example site',
    site_url: 'https://example.org',
    timezone: 'UTC',
    effective_render_mode: 'live',
    automatic_publishing: true,
    languages: [{ code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true }],
  });
  const root = createRootRoute();
  const page = createRoute({
    getParentRoute: () => root,
    path: '/comments',
    validateSearch: CommentSearch,
    component: CommentsTestRoute,
  });
  function CommentsTestRoute() {
    const search = page.useSearch();
    const navigate = page.useNavigate();
    return <CommentsModeration search={search} onSearch={(update, options) => void navigate({ search: update, ...options })} />;
  }
  const history = createMemoryHistory({ initialEntries: [start] });
  const router = createRouter({ routeTree: root.addChildren([page]), history, origin: 'http://admin.test' });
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
    calls,
    store,
    history,
    close: async () => {
      await act(async () => mounted.unmount());
      host.remove();
      client.clear();
    },
  };
}

test('someone without comments:moderate is told so and no comments request is made', async () => {
  const page = await mountComments({ role: 'author' });
  try {
    await settle(() => document.body.textContent?.includes('Your role cannot moderate comments.') ?? false, 'the refusal');
    expect(page.calls.filter((call) => call.url.startsWith('/comments'))).toEqual([]);
  } finally {
    await page.close();
  }
});

test('filters stay in the address but the exact email does not', async () => {
  const page = await mountComments({
    start: `/comments?tab=approved&lang=en&entry=${ENTRY_ID}`,
    rows: [comment(1, 'approved', { email: 'ada@example.com' })],
  });
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the approved row');
    const input = document.querySelector<HTMLInputElement>('.pg-search input');
    if (!input) throw new Error('the email filter is not rendered');
    await act(async () => {
      input.value = 'ada@example.com';
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    await settle(
      () => page.calls.some((call) => call.method === 'GET' && call.url.startsWith('/comments?') && call.url.includes('email=ada%40example.com')),
      'the filtered list request',
    );
    const filtered = page.calls.find((call) => call.url.includes('email=ada%40example.com'));
    expect(filtered?.url).toContain('state=approved');
    expect(filtered?.url).toContain('lang=en');
    expect(filtered?.url).toContain(`entry_id=${ENTRY_ID}`);
    expect(page.history.location.search).toContain('tab=approved');
    expect(page.history.location.search).toContain('lang=en');
    expect(page.history.location.search).toContain('entry=');
    expect(page.history.location.search).not.toContain('email');
    expect(page.history.location.search).not.toContain('ada%40example.com');
    expect(page.history.location.search).not.toContain('ada@example.com');
  } finally {
    await page.close();
  }
});

test('a bulk answer of 409 says the comment changed, reloads the list and keeps the filters', async () => {
  const page = await mountComments({ start: '/comments?lang=en', rows: [comment(1), comment(2)] });
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the pending rows');
    const firstBox = document.querySelector<HTMLElement>('[role="checkbox"]');
    if (!firstBox) throw new Error('the page selection checkbox is not rendered');
    await act(async () => firstBox.closest('label')?.querySelector<HTMLInputElement>('input')?.click());
    await settle(() => document.body.textContent?.includes('2 selected') ?? false, 'the selection');
    const first = page.store[0];
    if (!first) throw new Error('the first comment is missing');
    first.version = 2;
    const before = page.calls.filter((call) => call.method === 'GET' && call.url.startsWith('/comments?')).length;
    await clickButton('Approve');
    await settle(() => page.calls.some((call) => call.method === 'POST' && call.url === '/comments/bulk'), 'the bulk request');
    await settle(() => document.body.textContent?.includes('A comment changed while you worked. The list was reloaded.') ?? false, 'the conflict message');
    await settle(() => page.calls.filter((call) => call.method === 'GET' && call.url.startsWith('/comments?')).length > before, 'the reloaded list');
    expect(page.history.location.search).toContain('lang=en');
    const reload = page.calls.filter((call) => call.method === 'GET' && call.url.startsWith('/comments?')).at(-1);
    expect(reload?.url).toContain('lang=en');
    expect(document.body.textContent).toContain('Person 1');
  } finally {
    await page.close();
  }
});

test('delete by email first counts every state, says there is no undo, and deletes on the named button', async () => {
  const rows = [
    comment(1, 'pending', { email: 'same@example.com' }),
    comment(2, 'spam', { email: 'same@example.com', name: 'Spam person' }),
    comment(3, 'pending', { email: 'other@example.com', name: 'Other person' }),
  ];
  const page = await mountComments({ rows });
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the pending rows');
    const actions = document.querySelector<HTMLElement>('button[aria-label="Actions for comment by Person 1"]');
    if (!actions) throw new Error('the row actions are not rendered');
    await act(async () => actions.click());
    await settle(() => menuItem('Delete everything from this address…') !== undefined, 'the delete menu item');
    await act(async () => menuItem('Delete everything from this address…')?.click());
    await settle(() => document.querySelector('[role="alertdialog"]') !== null, 'the confirmation');
    await settle(
      () => page.calls.filter((call) => call.method === 'GET' && call.url.startsWith('/comments?') && call.url.includes('limit=1') && call.url.includes('email=same%40example.com')).length === 4,
      'the four counts',
    );
    await settle(() => document.querySelector('[role="alertdialog"]')?.textContent?.includes('2 comments') ?? false, 'the count in the confirmation');
    const dialogText = document.querySelector('[role="alertdialog"]')?.textContent;
    expect(dialogText).toContain('1 pending, 0 approved, 1 spam, 0 trash');
    expect(dialogText).toContain('There is no undo.');
    const deleteButton = button('Delete everything from this address (2 comments)');
    expect(deleteButton).not.toBeUndefined();
    await act(async () => deleteButton?.click());
    await settle(() => page.calls.some((call) => call.method === 'POST' && call.url === '/comments/delete-by-email'), 'the delete request');
    expect(page.calls.find((call) => call.url === '/comments/delete-by-email')?.body).toBe('{"email":"same@example.com"}');
    await settle(() => document.querySelector('[role="alertdialog"]') === null, 'the confirmation to close');
    expect(page.store.some((row) => row.email === 'same@example.com')).toBe(false);
  } finally {
    await page.close();
  }
});

test('an approved reply under an unapproved first comment says why it is hidden', async () => {
  const parent = comment(1, 'pending', {
    name: 'First person',
    body: 'First <b>comment</b>\nwith a line break',
  });
  delete parent.email;
  const reply = comment(2, 'approved', {
    parent_id: parent.id,
    name: 'Reply person',
    body: 'An answer with averyveryveryveryveryveryveryveryveryveryverylongword',
  });
  const page = await mountComments({ start: '/comments?tab=approved', rows: [parent, reply] });
  try {
    await settle(() => document.body.textContent?.includes('Reply person') ?? false, 'the approved reply');
    await act(async () => document.querySelector<HTMLElement>('.cm-open')?.click());
    await settle(() => document.querySelector('[role="dialog"]') !== null, 'the open comment');
    await settle(() => document.body.textContent?.includes('Hidden, because the comment it answers is not approved') ?? false, 'the hidden-reply note');
    expect(document.body.textContent).toContain('First <b>comment</b>');
    expect(document.querySelector('.cm-body b')).toBeNull();
    const headings = [...document.querySelectorAll('[role="dialog"] h3')].map((item) => item.textContent);
    expect(headings).toEqual(['Comment', 'In answer to']);
    const bodies = [...document.querySelectorAll<HTMLElement>('.cm-body')].map((item) => item.className);
    expect(bodies.length).toBeGreaterThan(1);
  } finally {
    await page.close();
  }
});

test('a comment on an entry the moderator may not open names no title, path or link', async () => {
  const hidden = comment(1, 'pending', { entry: { id: ENTRY_ID, lang: 'en', restricted: true } });
  const page = await mountComments({ rows: [hidden] });
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the comment');
    const cell = document.querySelector('td[data-label="Entry"]');
    expect(cell?.textContent).toBe('An entry you may not openen');
    expect(cell?.querySelector('a')).toBeNull();
    await act(async () => document.querySelector<HTMLElement>('.cm-open')?.click());
    await settle(() => document.querySelector('[role="dialog"]') !== null, 'the open comment');
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('An entry you may not open');
    expect(document.querySelector('[role="dialog"] a')).toBeNull();
  } finally {
    await page.close();
  }
});

test('approving everything on the last page shows the page before it', async () => {
  const rows = Array.from({ length: 51 }, (_, n) => comment(n + 1));
  const page = await mountComments({ start: '/comments?page=2', rows });
  try {
    await settle(() => document.querySelectorAll('.cm-open').length === 1, 'the last page');
    await act(async () => document.querySelector<HTMLElement>('.cm-open')?.click());
    await settle(() => button('Approve') !== undefined, 'the open comment');
    await clickButton('Approve');
    await settle(() => document.querySelectorAll('.cm-open').length === 50, 'the first page');
    expect(page.history.location.search).not.toContain('page=2');
  } finally {
    await page.close();
  }
});

test('rows of the tab before cannot be acted on while the next tab loads', async () => {
  let release = () => {};
  const page = await mountComments({
    start: '/comments?tab=approved',
    rows: [comment(1, 'approved'), comment(2, 'pending')],
    before: ({ url }) => (url.includes('state=pending') && url.includes('limit=50') ? new Promise((resolve) => (release = resolve)) : undefined),
  });
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the approved comment');
    await act(async () => [...document.querySelectorAll<HTMLElement>('[role="tab"]')].find((tab) => tab.textContent === 'Pending')?.click());
    await settle(() => page.history.location.search.includes('tab=pending'), 'the pending tab');
    expect(document.body.textContent).toContain('Person 1');
    const controls = [...document.querySelectorAll<HTMLElement>('table button, table [role="checkbox"]')];
    expect(controls.length).toBe(4);
    expect(controls.filter((item) => !item.hasAttribute('disabled') && item.getAttribute('aria-disabled') !== 'true')).toEqual([]);
    await act(async () => release());
    await settle(() => document.body.textContent?.includes('Person 2') ?? false, 'the pending comment');
    expect(document.querySelector<HTMLButtonElement>('.cm-open')?.disabled).toBe(false);
  } finally {
    await page.close();
  }
});

test('delete by email waits for a fresh count when the question is opened again', async () => {
  let hold = false;
  const page = await mountComments({
    rows: [comment(1)],
    before: ({ url }) => (hold && url.includes('email=') ? new Promise(() => {}) : undefined),
  });
  const ask = async () => {
    await act(async () => document.querySelector<HTMLElement>('.cm-open')?.click());
    await settle(() => button('Delete everything from this address…') !== undefined, 'the open comment');
    await clickButton('Delete everything from this address…');
  };
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the comment');
    await ask();
    await settle(() => button('Delete everything from this address (1 comment)')?.disabled === false, 'the first count');
    await clickButton('Cancel');
    await settle(() => document.querySelector('[role="alertdialog"]') === null, 'the closed question');
    hold = true;
    await clickButton('Delete everything from this address…');
    await settle(() => document.querySelector('[role="alertdialog"]') !== null, 'the question again');
    expect(button('Delete everything from this address (1 comment)')).toBeUndefined();
    expect(button('Loading…')?.disabled).toBe(true);
  } finally {
    await page.close();
  }
});

test('a conflict whose reload fails does not say that the list was reloaded', async () => {
  let down = false;
  const page = await mountComments({
    rows: [comment(1)],
    before: ({ method, url }) => {
      if (method === 'PATCH') {
        down = true;
        return Response.json({ status: 409, detail: 'the comment changed' }, { status: 409 });
      }
      return down && url.startsWith('/comments?') ? Response.json({ status: 503, detail: 'down' }, { status: 503 }) : undefined;
    },
  });
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the comment');
    await act(async () => document.querySelector<HTMLElement>('.cm-open')?.click());
    await settle(() => button('Approve') !== undefined, 'the open comment');
    await clickButton('Approve');
    await settle(() => document.body.textContent?.includes('The list could not be reloaded') ?? false, 'the failed reload');
    expect(document.body.textContent).not.toContain('The list was reloaded.');
  } finally {
    await page.close();
  }
});

test('someone who cannot read entries sees the entry filter of a link and can clear it', async () => {
  const page = await mountComments({ start: `/comments?entry=${ENTRY_ID}`, capabilities: ['comments:moderate'] });
  try {
    await settle(() => button('Clear entry filter') !== undefined, 'the way to clear the filter');
    await clickButton('Clear entry filter');
    await settle(() => !page.history.location.search.includes(ENTRY_ID), 'the cleared filter');
  } finally {
    await page.close();
  }
});

test('delete by email stays off while a lost connection holds the new count back', async () => {
  const page = await mountComments({ rows: [comment(1)] });
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the comment');
    await act(async () => document.querySelector<HTMLElement>('.cm-open')?.click());
    await settle(() => button('Delete everything from this address…') !== undefined, 'the open comment');
    await clickButton('Delete everything from this address…');
    await settle(() => button('Delete everything from this address (1 comment)')?.disabled === false, 'the first count');
    await clickButton('Cancel');
    await settle(() => document.querySelector('[role="alertdialog"]') === null, 'the closed question');
    onlineManager.setOnline(false);
    await clickButton('Delete everything from this address…');
    await settle(() => document.querySelector('[role="alertdialog"]') !== null, 'the question again');
    expect(button('Loading…')?.disabled).toBe(true);
  } finally {
    await page.close();
  }
});

test('a conflict does not say that the list was reloaded when the connection is lost', async () => {
  const page = await mountComments({
    rows: [comment(1)],
    before: ({ method }) => {
      if (method !== 'PATCH') return undefined;
      onlineManager.setOnline(false);
      return Response.json({ status: 409, detail: 'the comment changed' }, { status: 409 });
    },
  });
  try {
    await settle(() => document.body.textContent?.includes('Person 1') ?? false, 'the comment');
    await act(async () => document.querySelector<HTMLElement>('.cm-open')?.click());
    await settle(() => button('Approve') !== undefined, 'the open comment');
    await clickButton('Approve');
    await settle(() => document.body.textContent?.includes('A comment changed while you worked.') ?? false, 'the conflict message');
    expect(document.body.textContent).not.toContain('The list was reloaded.');
  } finally {
    await page.close();
  }
});
