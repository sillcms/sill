/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, setDefaultTimeout, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { Profile } from './api';
import { type BulkResult, type Entry, entryKeys } from './entries';
import { Route as EntriesRoute } from './routes/_app/entries';
import { ContentLanguage } from './shell/Shell';
import { BUILT_IN_MODEL } from './test-content-model';
import { Toasts } from './Toasts';

// A loaded machine can take longer than Bun's five seconds over a whole page.
setDefaultTimeout(120_000);

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
  localStorage.clear();
});

function profile(role: Profile['role']): Profile {
  return {
    id: 'u1',
    email: 'a@example.com',
    name: 'Ann',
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

function entry(id: string, title: string, authorId: string, status: Entry['status'] = 'draft'): Entry {
  return {
    id,
    type: 'post',
    slug: id,
    lang: 'en',
    translation_group: `g-${id}`,
    author_id: authorId,
    status,
    title,
    body: [],
    seo: {},
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    translation_status: 'done',
    source_changed: false,
    comments_closed: false,
    excerpt: '',
    version: 1,
  };
}

// A server with one list of entries. bulk answers a bulk request and may
// change the list the next read returns.
function backend(role: Profile['role'], rows: Entry[], bulk: (ids: string[], rows: Entry[]) => { results: BulkResult[]; rows: Entry[]; after?: Promise<void> } = () => ({ results: [], rows })) {
  const state = { rows, sent: new Array<string[]>() };
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request, init?: RequestInit) => {
      const path = new URL(String(input), 'http://localhost').pathname.replace('/api/v1/admin', '');
      if (path === '/session') return Response.json({ data: profile(role) });
      if (path === '/content-model') return Response.json({ data: BUILT_IN_MODEL });
      if (path === '/entries/bulk') {
        const ids: string[] = JSON.parse(String(init?.body)).ids;
        state.sent.push(ids);
        const answer = bulk(ids, state.rows);
        await answer.after;
        state.rows = answer.rows;
        return Response.json({ results: answer.results });
      }
      if (path === '/entries') {
        return Response.json({
          data: state.rows,
          total: state.rows.length,
          status_counts: { draft: 0, scheduled: 0, published: 0, private: 0, trash: 0 },
          author_counts: [],
          tag_counts: [],
          category_counts: [],
        });
      }
      if (path === '/entry-views') {
        return Response.json({ data: { views: [], total: 0, default_view_id: null, default_view: null, can_save: true, can_share: false } });
      }
      if (path === '/entry-views/columns') return Response.json({ data: { type: 'all', columns: [] } });
      return Response.json({ data: [], total: 0 });
    },
    { preconnect: realFetch.preconnect },
  );
  return state;
}

async function mount() {
  const component = EntriesRoute.options.component;
  if (!component) throw new Error('the entries route has no component');
  const root = createRootRoute();
  const route = createRoute({ getParentRoute: () => root, path: '/entries', validateSearch: EntriesRoute.options.validateSearch, component });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: ['/entries'] }) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={client}>
        <ContentLanguage.Provider value="en">
          <RouterProvider router={router} />
          <Toasts />
        </ContentLanguage.Provider>
      </QueryClientProvider>,
    );
  });
  return {
    host,
    refetch: () => act(() => client.invalidateQueries({ queryKey: entryKeys.lists() })),
    unmount: () => act(async () => mounted.unmount()),
  };
}

async function until(check: () => boolean, what: string) {
  const deadline = Date.now() + 60_000;
  while (!check() && Date.now() < deadline) await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${document.body.textContent}`);
}

const dialogButton = (label: string) => [...document.querySelectorAll<HTMLButtonElement>('[role="alertdialog"] button')].find((b) => b.textContent === label);
const button = (label: string) => [...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);
const rowBox = (title: string) =>
  [...document.querySelectorAll<HTMLElement>('tbody label')].find((l) => l.textContent?.trim() === `Select ${title}`);
async function click(el: HTMLElement | undefined) {
  if (!el) throw new Error('no control to click');
  await act(async () => el.click());
}
const bar = () => document.querySelector('[role="toolbar"][aria-label="Bulk actions"]')?.textContent ?? '';
const toasts = () => [...document.querySelectorAll('.ui-toast-text')].map((t) => t.textContent);

const mine = [entry('e1', 'Winter menu', 'u1'), entry('e2', 'Opening hours', 'u1')];
const theirs = entry('e3', 'Summer menu', 'u2');

// Publishes what u1 wrote and refuses the rest, as the API does for an author.
const authorBulk = (ids: string[], rows: Entry[]) => ({
  results: ids.map((id) => (rows.find((e) => e.id === id)?.author_id === 'u1' ? { id, ok: true } : { id, ok: false, error: 'forbidden' })),
  rows,
});


test('a published entry with a working draft carries a neutral badge', async () => {
  const live = { ...entry('e1', 'Winter menu', 'u1', 'published'), has_draft: true };
  const plain = { ...entry('e2', 'Opening hours', 'u1', 'published'), has_draft: false };
  backend('administrator', [live, plain]);
  const page = await mount();
  try {
    await until(() => rowBox('Winter menu') !== undefined, 'the list');
    const row = (title: string) => rowBox(title)?.closest('tr')?.textContent ?? '';
    expect(row('Winter menu')).toContain('Unpublished changes');
    expect(row('Opening hours')).not.toContain('Unpublished changes');
  } finally {
    await page.unmount();
  }
});

test('a refused bulk publish names the entry and the reason, and keeps only it selected', async () => {
  const server = backend('author', [...mine, theirs], authorBulk);
  const page = await mount();
  try {
    await until(() => rowBox('Summer menu') !== undefined, 'the list');
    for (const title of ['Winter menu', 'Opening hours', 'Summer menu']) await click(rowBox(title));
    expect(bar()).toContain('3 selected');
    await click(button('Publish'));
    await until(() => bar().includes('1 selected'), 'the refused entry alone');
    expect(server.sent).toEqual([['e1', 'e2', 'e3']]);
    expect(toasts()).toContain('Could not publish 1 entry:\n“Summer menu”: you can’t publish this entry');
  } finally {
    await page.unmount();
  }
});

test('a refused entry that left the list is no longer selected', async () => {
  const server = backend('author', [...mine, theirs], (ids, rows) => ({ ...authorBulk(ids, rows), rows: mine }));
  const page = await mount();
  try {
    await until(() => rowBox('Summer menu') !== undefined, 'the list');
    await click(rowBox('Winter menu'));
    await click(rowBox('Summer menu'));
    await click(button('Publish'));
    await until(() => rowBox('Summer menu') === undefined, 'the list without the refused entry');
    expect(bar()).toBe('');
    await click(rowBox('Opening hours'));
    expect(bar()).toContain('1 selected');
    await click(button('Publish'));
    await until(() => server.sent.length === 2, 'the second bulk action');
    expect(server.sent[1]).toEqual(['e2']);
  } finally {
    await page.unmount();
  }
});

test('an entry that left the list and came back is not selected again', async () => {
  const server = backend('author', mine);
  const page = await mount();
  try {
    await until(() => rowBox('Winter menu') !== undefined, 'the list');
    await click(rowBox('Winter menu'));
    await click(rowBox('Opening hours'));
    server.rows = mine.slice(1);
    await page.refetch();
    await until(() => rowBox('Winter menu') === undefined, 'the list without the entry');
    server.rows = mine;
    await page.refetch();
    await until(() => rowBox('Winter menu') !== undefined, 'the entry back in the list');
    expect(bar()).toContain('1 selected');
    await click(button('Move to trash'));
    await until(() => dialogButton('Move to trash')?.disabled === false, 'the question');
    expect(server.sent).toEqual([]);
    await click(dialogButton('Move to trash'));
    await until(() => server.sent.length === 1, 'the bulk action');
    expect(server.sent).toEqual([['e2']]);
  } finally {
    await page.unmount();
  }
});

test('a refused entry that left the list and came back during the request is not selected again', async () => {
  const answered = Promise.withResolvers<void>();
  const rows = [...mine, theirs];
  const server = backend('author', rows, (ids, now) => ({ ...authorBulk(ids, now), after: answered.promise }));
  const page = await mount();
  try {
    await until(() => rowBox('Summer menu') !== undefined, 'the list');
    await click(rowBox('Winter menu'));
    await click(rowBox('Summer menu'));
    await click(button('Publish'));
    await until(() => server.sent.length === 1, 'the bulk action');
    server.rows = mine;
    await page.refetch();
    await until(() => rowBox('Summer menu') === undefined, 'the list without the entry');
    server.rows = rows;
    await page.refetch();
    await until(() => rowBox('Summer menu') !== undefined, 'the entry back in the list');
    answered.resolve();
    await until(() => toasts().some((t) => t?.includes('Could not publish 1 entry')), 'the refusal');
    expect(bar()).toBe('');
  } finally {
    await page.unmount();
  }
});

test('the bulk bar offers a status change only when the user may publish a selected entry', async () => {
  backend('author', [...mine, theirs]);
  const page = await mount();
  try {
    await until(() => rowBox('Summer menu') !== undefined, 'the list');
    await click(rowBox('Summer menu'));
    expect(bar()).toBe('1 selectedExport selectedClear');
    await click(rowBox('Winter menu'));
    expect(bar()).toBe('2 selectedPublishMove to trashExport selectedClear');
  } finally {
    await page.unmount();
  }
});

test('Change author offers nobody from an earlier search while the next one is on its way', async () => {
  backend('administrator', mine);
  const server = globalThis.fetch;
  const found = Promise.withResolvers<void>();
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (!url.pathname.endsWith('/users')) return server(input, init);
      if (url.searchParams.get('q') === 'zed') await found.promise;
      return Response.json({ data: [url.searchParams.get('q') === 'zed' ? { id: 'u9', name: 'Zed', can_edit_entries: true } : { id: 'u2', name: 'Ada', can_edit_entries: true }] });
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount();
  try {
    await until(() => rowBox('Winter menu') !== undefined, 'the list');
    await click(rowBox('Winter menu'));
    await click(button('Change author…'));
    const people = () => [...document.querySelectorAll('.el-tag-pop li')].map((li) => li.querySelector('.el-person')?.lastChild?.textContent);
    await until(() => people().includes('Ada'), 'the first people');
    const input = document.querySelector<HTMLInputElement>('.el-tag-pop input');
    await act(async () => {
      if (!input) return;
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, 'zed');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    expect(people()).toEqual([]);
    found.resolve();
    await until(() => people().includes('Zed'), 'the person searched for');
  } finally {
    await page.unmount();
  }
});

test('Change author offers only people who can take over a selected entry', async () => {
  backend('editor', [...mine, theirs]);
  const server = globalThis.fetch;
  const capabilities = ['entries:read', 'entries:edit_own', 'entries:edit_any', 'entries:publish_own'];
  const userRequests: URL[] = [];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname.endsWith('/session')) return Response.json({ data: { ...profile('editor'), capabilities } });
      if (url.pathname.endsWith('/users')) {
        userRequests.push(url);
        return Response.json({
          data: [{ id: 'u1', name: 'Me', can_edit_entries: true }, { id: 'u3', name: 'Ada', can_edit_entries: true }, { id: 'u4', name: 'Reader', can_edit_entries: false }],
        });
      }
      return server(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount();
  const people = () => [...document.querySelectorAll('.el-tag-pop li')].map((li) => li.querySelector('.el-person')?.lastChild?.textContent);
  try {
    await until(() => rowBox('Summer menu') !== undefined, 'the list');
    await click(rowBox('Summer menu'));
    await click(button('Change author…'));
    await until(() => people().length > 0, 'the people');
    expect(people()).toEqual(['Ada']);
    expect(userRequests.some((url) => url.searchParams.get('can_edit_entries') === 'true')).toBe(true);
    // The user's own entry is theirs already, and the colleague's one stays out of their reach.
    await click(rowBox('Winter menu'));
    if (people().length === 0) await click(button('Change author…'));
    await until(() => people().length > 0, 'the people');
    expect(people()).toEqual(['Ada']);
  } finally {
    await page.unmount();
  }
});

async function menuOf(title: string): Promise<string[]> {
  await click([...document.querySelectorAll<HTMLElement>('button')].find((b) => b.getAttribute('aria-label') === `Actions for ${title}`));
  const items = () => [...document.querySelectorAll('[role="menuitem"]')].map((m) => m.textContent?.trim() ?? '');
  await until(() => items().includes('Duplicate'), `the menu of ${title}`);
  return items();
}

test('the row menu offers the trash and its undo only where the API allows a status change', async () => {
  for (const [row, item, offered] of [
    [entry('e1', 'Winter menu', 'u1'), 'Move to trash', true],
    [theirs, 'Move to trash', false],
    [entry('e4', 'Old menu', 'u1', 'trash'), 'Restore as draft', true],
    [entry('e5', 'Their old menu', 'u2', 'trash'), 'Restore as draft', false],
  ] as const) {
    backend('author', [row]);
    const page = await mount();
    try {
      await until(() => rowBox(row.title) !== undefined, 'the list');
      expect([row.title, (await menuOf(row.title)).includes(item)]).toEqual([row.title, offered]);
    } finally {
      await page.unmount();
      document.body.innerHTML = '';
    }
  }
});

test('the row menu offers a copy only to people who may create entries', async () => {
  for (const [capabilities, offered] of [
    [['entries:read', 'entries:edit_own', 'entries:edit_any', 'entries:create'], true],
    [['entries:read', 'entries:edit_own', 'entries:edit_any'], false],
  ] as const) {
    backend('desk', mine);
    const answer = globalThis.fetch;
    globalThis.fetch = Object.assign(
      async (input: string | URL | Request, init?: RequestInit) =>
        String(input).endsWith('/session') ? Response.json({ data: { ...profile('desk'), capabilities } }) : answer(input, init),
      { preconnect: realFetch.preconnect },
    );
    const page = await mount();
    try {
      await until(() => rowBox('Winter menu') !== undefined, 'the list');
      await click([...document.querySelectorAll<HTMLElement>('button')].find((b) => b.getAttribute('aria-label') === 'Actions for Winter menu'));
      const items = () => [...document.querySelectorAll('[role="menuitem"]')].map((m) => m.textContent?.trim() ?? '');
      await until(() => items().length > 0, 'the menu');
      expect([capabilities.length, items().includes('Duplicate')]).toEqual([capabilities.length, offered]);
    } finally {
      await page.unmount();
      document.body.innerHTML = '';
    }
  }
});

test('the row menu moves an entry to the trash only after the question is answered', async () => {
  backend('editor', [entry('e1', 'Winter menu', 'u1')]);
  const answer = globalThis.fetch;
  const writes: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request, init?: RequestInit) => {
      if (init?.method === 'POST') writes.push(`${new URL(String(input), 'http://localhost').pathname} ${String(init.body)}`);
      return answer(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount();
  const trash = async () => {
    await menuOf('Winter menu');
    await click([...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((m) => m.textContent?.trim() === 'Move to trash'));
    await until(() => dialogButton('Move to trash')?.disabled === false, 'the question');
  };
  try {
    await until(() => rowBox('Winter menu') !== undefined, 'the list');
    await trash();
    await click(dialogButton('Cancel'));
    await until(() => dialogButton('Move to trash') === undefined, 'the dialog to close');
    expect(writes).toEqual([]);
    await trash();
    await click(dialogButton('Move to trash'));
    await until(() => writes.length > 0, 'the status change');
    expect(writes).toEqual(['/api/v1/admin/entries/e1/status {"status":"trash"}']);
  } finally {
    await page.unmount();
  }
});

test('a contributor gets no bulk Publish or Move to trash, which the API refuses whole', async () => {
  backend('contributor', mine);
  const page = await mount();
  try {
    await until(() => rowBox('Winter menu') !== undefined, 'the list');
    await click(rowBox('Winter menu'));
    expect(bar()).toBe('1 selectedExport selectedClear');
  } finally {
    await page.unmount();
  }
});
