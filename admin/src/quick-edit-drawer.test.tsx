/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { Profile } from './api';
import { contentModelQuery } from './content-model';
import { type Entry, entryKeys } from './entries';
import { siteQuery } from './nav';
import { publishStateKeys } from './publish-state-query';
import { QuickEditDrawer } from './QuickEdit';
import { closeToasts } from './toast';
import { Toasts } from './Toasts';
import { EVENT_MODEL } from './test-content-model';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  closeToasts();
});

const admin: Profile = {
  id: 'u1',
  email: 'a@example.com',
  name: 'Admin',
  role: 'administrator',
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
  capabilities: capabilitiesFor('administrator'),
  edits_own_published: editsOwnPublished('administrator'),
};

const entry: Entry = {
  id: 'e1',
  type: 'post',
  lang: 'en',
  slug: 'news',
  title: 'News',
  body: [],
  seo: {},
  status: 'draft',
  version: 2,
  translation_status: 'in_progress',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
  has_draft: false,
  translation_group: 'group',
  created_at: '',
  updated_at: '',
  author: { id: 'u1', name: 'Admin' },
};

async function settle(done: () => boolean) {
  for (let i = 0; i < 100 && !done(); i++) {
    await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  }
  expect(done()).toBe(true);
}

async function renderDrawer(direction: 'ltr' | 'rtl' = 'ltr', profile = admin, edited = entry) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(entryKeys.detail('e1'), edited);
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'UTC', effective_render_mode: 'live', automatic_publishing: true, languages: [{ code: 'en', name: 'English', direction, url_prefix: '', is_default: true }] });
  const root = createRootRoute();
  const page = createRoute({
    getParentRoute: () => root,
    path: '/',
    component: () => <QuickEditDrawer entry={edited} open profile={profile} onOpenChange={() => {}} />,
  });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }) });
  await router.load();
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
        <Toasts />
      </QueryClientProvider>,
    );
  });
  return { client, mounted };
}


test('saving a published entry says the change is not live yet', async () => {
  const published = { ...entry, status: 'published' as const };
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (init?.method === 'PUT' && url.pathname.endsWith('/entries/e1')) {
        return Response.json({ data: { ...published, version: 3, has_draft: true } });
      }
      if (url.pathname.endsWith('/entries/e1')) return Response.json({ data: published });
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
  const { client, mounted } = await renderDrawer('ltr', admin, published);
  try {
    client.setQueryData(publishStateKeys.all, {});
    const form = () => document.querySelector<HTMLFormElement>('#quick-edit');
    await settle(() => form() !== null);
    await act(async () => form()?.requestSubmit());
    await settle(() => document.body.textContent?.includes('Saved to the working draft.') ?? false);
    expect(document.body.textContent).toContain('Saved to the working draft. The change is not live yet.');
    expect(client.getQueryState(publishStateKeys.all)?.isInvalidated).toBe(true);
  } finally {
    await act(async () => mounted.unmount());
  }
});

test('a quick edit save after a 409 keeps the opened version instead of overwriting', async () => {
  const ifMatch: (string | null)[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (init?.method === 'PUT') {
        ifMatch.push(new Headers(init.headers).get('If-Match'));
        return Response.json({ detail: 'Changed elsewhere.', code: 'stale_version', current_version: 3 }, { status: 409 });
      }
      // The refetch after the conflict sees the other editor's newer version.
      if (url.endsWith('/entries/e1')) return Response.json({ data: { ...entry, version: 3, title: 'Theirs' } });
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
  const { client, mounted } = await renderDrawer();
  try {
    const form = () => document.querySelector<HTMLFormElement>('#quick-edit');
    await settle(() => form() !== null);
    await act(async () => form()?.requestSubmit());
    await settle(() => client.getQueryData<Entry>(entryKeys.detail('e1'))?.version === 3);
    await act(async () => form()?.requestSubmit());
    await settle(() => ifMatch.length === 2);
    expect(ifMatch).toEqual(['"2"', '"2"']);
  } finally {
    await act(async () => mounted.unmount());
  }
});

test('an author found by search stays shown after the picker closes', async () => {
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname.endsWith('/users')) {
        const found = url.searchParams.get('q') ? [{ id: 'u9', name: 'Grace Hopper', can_edit_entries: true }] : [{ id: 'u2', name: 'Ada', can_edit_entries: true }];
        return Response.json({ data: found });
      }
      if (url.pathname.endsWith('/entries/e1')) return Response.json({ data: entry });
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
  const { mounted } = await renderDrawer();
  try {
    const trigger = () => document.querySelector<HTMLButtonElement>('.qe-author');
    await settle(() => trigger() !== null);
    await act(async () => trigger()?.click());
    const search = () => document.querySelector<HTMLInputElement>('input[aria-label="Find a person"]');
    await settle(() => search() !== null);
    await act(async () => {
      const input = search();
      if (!input) return;
      const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
      setValue?.call(input, 'grace');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    const option = () => [...document.querySelectorAll<HTMLButtonElement>('button.ui-mi')].find((b) => b.textContent?.includes('Grace Hopper'));
    await settle(() => option() !== undefined);
    await act(async () => option()?.click());
    await settle(() => trigger()?.textContent?.includes('Grace Hopper') ?? false);
  } finally {
    await act(async () => mounted.unmount());
  }
});

test('the authors to choose from leave out a user whom the API would refuse', async () => {
  const userRequests: URL[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.pathname.endsWith('/users')) userRequests.push(url);
      return Response.json({
        data: url.pathname.endsWith('/users')
          ? [{ id: 'u1', name: 'Me', can_edit_entries: true }, { id: 'u4', name: 'Reader', can_edit_entries: false }, { id: 'u3', name: 'Ada', can_edit_entries: true }]
          : [],
      });
    },
    { preconnect: realFetch.preconnect },
  );
  const { mounted } = await renderDrawer(
    'ltr',
    { ...admin, role: 'desk', capabilities: ['entries:read', 'entries:edit_own', 'entries:edit_any', 'entries:publish_own'] },
    { ...entry, author_id: 'u2', author: { id: 'u2', name: 'Grace' } },
  );
  try {
    await settle(() => document.querySelector('.qe-author') !== null);
    await act(async () => document.querySelector<HTMLButtonElement>('.qe-author')?.click());
    const people = () => [...document.querySelectorAll('.el-tag-pop li .el-person')].map((p) => p.lastChild?.textContent);
    await settle(() => people().includes('Ada'));
    expect(people()).toEqual(['Grace', 'Ada']);
    expect(userRequests.some((url) => url.searchParams.get('can_edit_entries') === 'true')).toBe(true);
  } finally {
    await act(async () => mounted.unmount());
  }
});

test('quick edit reads the stored tags before replacing them after a lost answer', async () => {
  const oldTag = { id: 't1', taxonomy: 'tag', name: 'Old' };
  let stored = [oldTag];
  let dropped = false;
  let entryVersion = 2;
  let readsAfterWrite = 0;
  const termPuts: string[][] = [];
  const entryPuts: number[] = [];
  const version = () => stored.map((t) => t.id).join(',');
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      const method = init?.method ?? 'GET';
      if (method === 'PUT' && url.pathname.endsWith('/entries/e1/terms')) {
        const body: { term_ids: string[]; version: string } = JSON.parse(String(init?.body));
        if (body.version !== version()) return Response.json({ detail: 'Changed elsewhere.' }, { status: 409 });
        termPuts.push(body.term_ids);
        stored = body.term_ids.map((id) => ({ id, taxonomy: 'tag', name: id === 't1' ? 'Old' : id }));
        if (!dropped) {
          dropped = true;
          throw new TypeError('network connection lost');
        }
        return Response.json({ data: stored, version: version() });
      }
      if (method === 'PUT' && url.pathname.endsWith('/entries/e1')) {
        entryVersion += 1;
        entryPuts.push(entryVersion);
        return Response.json({ data: { ...entry, version: entryVersion } });
      }
      if (url.pathname.endsWith('/entries/e1/terms')) {
        if (dropped) {
          readsAfterWrite += 1;
          // The write's own reread and the query refresh fail, so the form keeps the stale cached tags.
          if (readsAfterWrite <= 2) return Response.json({ detail: 'Could not read the terms.' }, { status: 500 });
        }
        return Response.json({ data: stored, version: version() });
      }
      if (url.pathname.endsWith('/entries/e1')) return Response.json({ data: { ...entry, version: entryVersion } });
      if (url.pathname.endsWith('/terms')) return Response.json({ data: [oldTag], total: 1 });
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
  const { mounted } = await renderDrawer();
  try {
    const form = () => document.querySelector<HTMLFormElement>('#quick-edit');
    const remove = () => document.querySelector<HTMLButtonElement>('button[aria-label="Remove Old"]');
    await settle(() => form() !== null && remove() !== null);
    await act(async () => remove()?.click());
    await act(async () => form()?.requestSubmit());
    await settle(() => document.querySelector('[role="alert"]')?.textContent?.includes('tags were not') ?? false);
    expect(termPuts).toEqual([[]]);

    const picker = () => document.querySelector<HTMLElement>('.ui-cbx');
    await act(async () => picker()?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true })));
    const old = () => [...document.querySelectorAll<HTMLElement>('.ui-mi')].find((row) => row.textContent === 'Old');
    await settle(() => old() !== undefined);
    await act(async () => old()?.click());
    await act(async () => form()?.requestSubmit());
    await settle(() => entryPuts.length === 2);
    await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
    expect(termPuts.length).toBe(2);
    expect(termPuts[1]).toEqual(['t1']);
  } finally {
    await act(async () => mounted.unmount());
  }
});

test('a tag taken off and put back does not remove a tag someone else added', async () => {
  const oldTag = { id: 't1', taxonomy: 'tag', name: 'Old' };
  const puts: string[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const { pathname } = new URL(String(input), 'http://localhost');
      if (init?.method === 'PUT') {
        puts.push(pathname);
        return Response.json({ data: pathname.endsWith('/terms') ? [oldTag] : { ...entry, version: 3 }, version: 'v2' });
      }
      if (pathname.endsWith('/entries/e1')) return Response.json({ data: entry });
      if (pathname.endsWith('/terms')) {
        const added = puts.length > 0 ? [{ id: 't9', taxonomy: 'tag', name: 'Added elsewhere' }] : [];
        return Response.json({ data: [oldTag, ...added], total: 1, version: 'v1' });
      }
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
  const { mounted } = await renderDrawer();
  try {
    const remove = () => document.querySelector<HTMLButtonElement>('button[aria-label="Remove Old"]');
    await settle(() => remove() !== null);
    await act(async () => remove()?.click());
    await act(async () => document.querySelector('.ui-cbx')?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true })));
    const old = () => [...document.querySelectorAll<HTMLElement>('.ui-mi')].find((row) => row.textContent === 'Old');
    await settle(() => old() !== undefined);
    await act(async () => old()?.click());
    await settle(() => remove() !== null);
    await act(async () => document.querySelector<HTMLFormElement>('#quick-edit')?.requestSubmit());
    await settle(() => puts.length > 0);
    await act(async () => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(puts).toEqual(['/api/v1/admin/entries/e1']);
  } finally {
    await act(async () => mounted.unmount());
  }
});

test('after a refused tag save, a tag put on and taken off again is not saved', async () => {
  const tags = ['Old', 'New'].map((name) => ({ id: name.toLowerCase(), taxonomy: 'tag', name }));
  const [oldTag, newTag] = tags;
  const termPuts: string[][] = [];
  let refused = false;
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const { pathname } = new URL(String(input), 'http://localhost');
      if (pathname.endsWith('/entries/e1/terms')) {
        if (init?.method === 'PUT') {
          if (!refused) {
            refused = true;
            return Response.json({ detail: 'Not now.' }, { status: 403 });
          }
          const body: { term_ids: string[] } = JSON.parse(String(init.body));
          termPuts.push(body.term_ids);
          return Response.json({ data: [], version: 'v3' });
        }
        // Someone else adds New after this form's second save has started.
        return Response.json({ data: entrySaves > 1 ? [oldTag, newTag] : [oldTag], version: 'v1' });
      }
      if (pathname.endsWith('/entries/e1')) {
        if (init?.method === 'PUT') entrySaves += 1;
        return Response.json({ data: { ...entry, version: 2 + entrySaves } });
      }
      if (pathname.endsWith('/terms')) return Response.json({ data: tags, total: 2 });
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
  let entrySaves = 0;
  const { mounted } = await renderDrawer();
  try {
    const remove = (name: string) => document.querySelector<HTMLButtonElement>(`button[aria-label="Remove ${name}"]`);
    const submit = () => act(async () => document.querySelector<HTMLFormElement>('#quick-edit')?.requestSubmit());
    await settle(() => remove('Old') !== null);
    await act(async () => remove('Old')?.click());
    await submit();
    await settle(() => document.querySelector('[role="alert"]')?.textContent?.includes('tags were not') ?? false);

    await act(async () => document.querySelector('.ui-cbx')?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true })));
    const option = () => [...document.querySelectorAll<HTMLElement>('.ui-mi')].find((row) => row.textContent === 'New');
    await settle(() => option() !== undefined);
    await act(async () => option()?.click());
    await settle(() => remove('New') !== null);
    await act(async () => remove('New')?.click());
    await submit();
    await settle(() => termPuts.length === 1);
    expect(termPuts).toEqual([['new']]);
  } finally {
    await act(async () => mounted.unmount());
  }
});

test('quick edit names its typist on the terms save, and says the entry was saved when that is refused', async () => {
  const tag = { id: 't1', taxonomy: 'tag', name: 'Old' };
  const typedBy: [string, string | null][] = [];
  const ifMatch: (string | null)[] = [];
  globalThis.fetch = Object.assign(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (init?.method === 'PUT') {
        const headers = new Headers(init.headers);
        const terms = url.endsWith('/terms');
        typedBy.push([terms ? 'terms' : 'entry', headers.get('X-CMS-User')]);
        if (terms) return Response.json({ detail: 'Typed by someone else.', code: 'user_changed' }, { status: 409 });
        ifMatch.push(headers.get('If-Match'));
        return Response.json({ data: { ...entry, version: 3 } });
      }
      if (url.endsWith('/entries/e1/terms')) return Response.json({ data: [tag], version: 'v1' });
      if (url.endsWith('/entries/e1')) return Response.json({ data: entry });
      if (url.includes('/terms?')) return Response.json({ data: [tag], total: 1 });
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
  const { mounted } = await renderDrawer();
  try {
    const form = () => document.querySelector<HTMLFormElement>('#quick-edit');
    const remove = () => document.querySelector<HTMLButtonElement>('button[aria-label="Remove Old"]');
    await settle(() => form() !== null && remove() !== null);
    await act(async () => remove()?.click());
    await act(async () => form()?.requestSubmit());
    await settle(() => document.querySelector('[role="alert"]') !== null);
    expect(document.querySelector('[role="alert"]')?.textContent).toContain(
      'The entry was saved, but its tags were not. Typed by someone else.',
    );
    expect(typedBy).toEqual([
      ['entry', 'u1'],
      ['terms', 'u1'],
    ]);
    // Saving again is on top of what this form just saved, not a stale copy.
    await act(async () => form()?.requestSubmit());
    await settle(() => ifMatch.length === 2);
    expect(ifMatch).toEqual(['"2"', '"3"']);
  } finally {
    await act(async () => mounted.unmount());
  }
});

test("the title and excerpt are typed in the entry language's direction, the slug left to right", async () => {
  globalThis.fetch = Object.assign(async () => Response.json({ data: [] }), { preconnect: realFetch.preconnect });
  const { mounted } = await renderDrawer('rtl');
  try {
    const field = (name: string) => document.querySelector(`#quick-edit [name="${name}"]`);
    await settle(() => field('title') !== null);
    expect(field('title')?.getAttribute('dir')).toBe('rtl');
    expect(field('excerpt')?.getAttribute('dir')).toBe('rtl');
    expect(field('excerpt')?.getAttribute('lang')).toBe('en');
    expect(field('slug')?.getAttribute('dir')).toBe('ltr');
  } finally {
    await act(async () => mounted.unmount());
  }
});
