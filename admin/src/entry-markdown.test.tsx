/// <reference types="bun" />
import { capabilitiesFor, editsOwnPublished } from './test-capabilities';
import './test-dom';
import { afterEach, beforeEach, expect, setDefaultTimeout, test } from 'bun:test';
import { QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import type { Profile } from './api';
import type { Entry } from './entries';
import { createQueryClient } from './query-client';
import { Route as EntriesRoute } from './routes/_app/entries';
import { pageOwner } from './session-expiry';
import { ContentLanguage } from './shell/Shell';
import { BUILT_IN_MODEL } from './test-content-model';
import { Toasts } from './Toasts';

// A loaded machine can take longer than Bun's five seconds over a whole page.
setDefaultTimeout(120_000);

const realFetch = globalThis.fetch;
const realClick = HTMLAnchorElement.prototype.click;
let saved: string[] = [];
beforeEach(() => {
  saved = [];
  HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
    saved.push(this.download);
  };
});
afterEach(() => {
  globalThis.fetch = realFetch;
  pageOwner.leave();
  HTMLAnchorElement.prototype.click = realClick;
  document.body.innerHTML = '';
  localStorage.clear();
});

function profile(capabilities: string[]): Profile {
  return {
    id: 'u1',
    email: 'a@example.com',
    name: 'Ann',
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
    capabilities,
    edits_own_published: editsOwnPublished('author'),
  };
}

function entry(id: string, title: string): Entry {
  return {
    id,
    type: 'post',
    slug: id,
    lang: 'en',
    translation_group: `g-${id}`,
    author_id: 'u1',
    status: 'draft',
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

const attachment = (name: string, headers: Record<string, string> = {}) =>
  new Response('file', { headers: { 'Content-Disposition': `attachment; filename="${name}"`, ...headers } });

// Shows the list with rows. answer gets each request that is not one of the
// list's own reads.
async function open(rows: Entry[], answer: (path: string, init: RequestInit | undefined) => Response | Promise<Response>, capabilities = capabilitiesFor('author')) {
  globalThis.fetch = Object.assign(
    async (input: string | URL | Request, init?: RequestInit) => {
      const path = new URL(String(input), 'http://localhost').pathname.replace('/api/v1/admin', '');
      if (path === '/session') return Response.json({ data: profile(capabilities) });
      if (path === '/content-model') return Response.json({ data: BUILT_IN_MODEL });
      if (path === '/entries') {
        const status_counts = { draft: 0, scheduled: 0, published: 0, private: 0, trash: 0 };
        return Response.json({ data: rows, total: rows.length, status_counts, author_counts: [], tag_counts: [], category_counts: [] });
      }
      if (path === '/entry-views') {
        return Response.json({ data: { views: [], total: 0, default_view_id: null, default_view: null, can_save: true, can_share: false } });
      }
      if (path === '/entry-views/columns') return Response.json({ data: { type: 'all', columns: [] } });
      if (/^\/entries\/(export|import|[^/]+\/export)$/.test(path)) return answer(path, init);
      return Response.json({ data: [], total: 0 });
    },
    { preconnect: realFetch.preconnect },
  );
  const component = EntriesRoute.options.component;
  if (!component) throw new Error('the entries route has no component');
  const root = createRootRoute();
  const list = createRoute({ getParentRoute: () => root, path: '/entries', validateSearch: EntriesRoute.options.validateSearch, component });
  const editor = createRoute({ getParentRoute: () => root, path: '/entries/$id', component: () => <p>The editor</p> });
  const router = createRouter({ routeTree: root.addChildren([list, editor]), history: createMemoryHistory({ initialEntries: ['/entries'] }) });
  const host = document.createElement('div');
  document.body.append(host);
  const mounted = createRoot(host);
  await act(async () => {
    mounted.render(
      <QueryClientProvider client={createQueryClient()}>
        <ContentLanguage.Provider value="en">
          <RouterProvider router={router} />
          <Toasts />
        </ContentLanguage.Provider>
      </QueryClientProvider>,
    );
  });
  await until(() => document.body.textContent?.includes(rows[0]?.title ?? 'No entries yet') ?? false, 'the list');
  return { at: () => router.state.location.pathname, [Symbol.asyncDispose]: () => act(async () => mounted.unmount()) };
}

async function until(check: () => boolean, what: string) {
  const deadline = Date.now() + 60_000;
  while (!check() && Date.now() < deadline) await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${document.body.textContent}`);
}

async function click(selector: string, text: string) {
  const el = [...document.querySelectorAll<HTMLElement>(selector)].find((e) => (e.getAttribute('aria-label') ?? e.textContent)?.trim() === text);
  if (!el) throw new Error(`no ${text}`);
  await act(async () => el.click());
}
const importButtons = () => [...document.querySelectorAll('button')].filter((b) => b.textContent?.trim() === 'Import Markdown');
const toasts = () => [...document.querySelectorAll('.ui-toast-text')].map((t) => t.textContent);

async function choose(file: File) {
  const input = document.querySelector<HTMLInputElement>('input[type="file"]');
  if (!input) throw new Error('no file input');
  Object.defineProperty(input, 'files', { value: [file], configurable: true });
  await act(async () => input.dispatchEvent(new Event('change', { bubbles: true })));
}

test('Download as Markdown saves the file under the name the API gives', async () => {
  const asked: string[] = [];
  await using _page = await open([entry('e1', 'Winter menu')], (path) => {
    asked.push(path);
    return attachment('winter.md');
  });
  await click('button', 'Actions for Winter menu');
  await until(() => document.querySelector('[role="menuitem"]') !== null, 'the menu');
  await click('[role="menuitem"]', 'Download as Markdown');
  await until(() => saved.length > 0, 'the file');
  expect([asked, saved]).toEqual([['/entries/e1/export'], ['winter.md']]);
});

test('Export selected saves one zip and says how many entries it leaves out', async () => {
  const asked: unknown[] = [];
  await using _page = await open([entry('e1', 'Winter menu'), entry('e2', 'Opening hours')], (_path, init) => {
    asked.push(JSON.parse(String(init?.body)));
    return attachment('entries.zip', { 'X-Skipped-Count': '1' });
  });
  await click('tbody label', 'Select Winter menu');
  await click('tbody label', 'Select Opening hours');
  await click('button', 'Export selected');
  await until(() => toasts().length > 0, 'the message');
  expect([asked, saved]).toEqual([[{ ids: ['e1', 'e2'] }], ['entries.zip']]);
  expect(toasts()).toEqual(['The zip leaves out 1 entry you can no longer open.']);
});

const downloadOne = async () => {
  await click('button', 'Actions for Winter menu');
  await until(() => document.querySelector('[role="menuitem"]') !== null, 'the menu');
  await click('[role="menuitem"]', 'Download as Markdown');
};
for (const [what, leave, files] of [
  ['is not saved after its user signed out', () => pageOwner.leave(), []],
  ['is not saved for the next user', () => pageOwner.open('u2'), []],
  ['is saved for the user who asked', () => {}, ['winter.md']],
] as const) {
  test(`a download that arrives late ${what}`, async () => {
    let arrive = (_: Response) => {};
    await using _page = await open([entry('e1', 'Winter menu')], () => new Promise<Response>((resolve) => (arrive = resolve)));
    pageOwner.open('u1');
    await downloadOne();
    leave();
    await act(async () => {
      arrive(attachment('winter.md'));
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(saved).toEqual([...files]);
  });
}

const exportSelected = async () => {
  await click('tbody label', 'Select Winter menu');
  await click('button', 'Export selected');
};
for (const [name, ask] of [['a download', downloadOne], ['an export of the selected entries', exportSelected]] as const) {
  test(`${name} past the limit says how long to wait`, async () => {
    await using _page = await open([entry('e1', 'Winter menu')], () => Response.json({ detail: 'too many exports, try again in a minute' }, { status: 429 }));
    await ask();
    await until(() => toasts().length > 0, 'the message');
    expect([toasts(), saved]).toEqual([['You exported a lot in a short time. Wait a minute and try again.'], []]);
  });
}

test('an export while another is still running says so', async () => {
  await using _page = await open([entry('e1', 'Winter menu')], () => Response.json({ detail: 'another export of yours is still running: wait for it to finish' }, { status: 409 }));
  await exportSelected();
  await until(() => toasts().length > 0, 'the message');
  expect([toasts(), saved]).toEqual([['Another export of yours is still running. Try again when it has finished.'], []]);
});

test('Import Markdown sends the file, opens the draft and shows what was left out', async () => {
  const sent: unknown[] = [];
  await using page = await open([], (_path, init) => {
    if (init?.body instanceof FormData) sent.push(init.body.get('file'));
    return Response.json({ data: entry('e9', 'Imported post'), notes: ['1 image was left out.'] }, { status: 201 });
  });
  // The page header and the empty state.
  expect(importButtons()).toHaveLength(2);
  const file = new File(['---\ntitle: Imported post\n---\n'], 'post.md');
  await choose(file);
  await until(() => page.at() === '/entries/e9', 'the editor');
  expect(sent).toEqual([file]);
  expect(toasts()).toEqual(['Imported “Imported post” with changes:\n1 image was left out.']);
});

test('a refused import keeps the list and shows the reason', async () => {
  await using page = await open([entry('e1', 'Winter menu')], () => Response.json({ detail: 'title is required' }, { status: 422 }));
  await choose(new File(['no title'], 'post.md'));
  await until(() => toasts().length > 0, 'the reason');
  expect([page.at(), toasts()]).toEqual(['/entries', ['title is required']]);
});

test('an import that is too large names the limit', async () => {
  await using _page = await open([], () => Response.json({ detail: 'file is too large' }, { status: 413 }));
  await choose(new File(['a'], 'post.md'));
  await until(() => toasts().length > 0, 'the reason');
  expect(toasts()).toEqual(['This file is too large to import: it may be at most 1 MB.']);
});

test('a phone, which has no page header, gets Import Markdown beside the views', async () => {
  const realMatch = window.matchMedia;
  window.matchMedia = (query) => Object.defineProperty(realMatch.call(window, query), 'matches', { value: true });
  try {
    await using _page = await open([entry('e1', 'Winter menu')], () => new Response(null, { status: 500 }));
    expect(importButtons().map((b) => b.parentElement?.className)).toEqual(['el-bar']);
  } finally {
    window.matchMedia = realMatch;
  }
});

test('a person who may not create entries gets no Import Markdown', async () => {
  await using _page = await open([], () => new Response(null, { status: 403 }), ['entries:read']);
  expect(importButtons()).toHaveLength(0);
  expect(document.querySelector('input[type="file"]')).toBeNull();
});
