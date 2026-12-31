/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from '../api';
import { contentModelQuery } from '../content-model';
import type { Entry } from '../entries';
import { formatDate } from '../format';
import { siteQuery } from '../nav';
import { preferencesQuery } from '../preferences';
import type { PTObject } from '../pt/convert';
import type { EntryLink } from '../references';
import { SlotContext } from '../shell/Shell';
import { profileFor } from '../test-capabilities';
import { EVENT_MODEL } from '../test-content-model';
import { EntryEditor } from './EntryEditor';

// The card for a link in the body, in the real entry editor, in happy-dom.

const realFetch = globalThis.fetch;

const linked = (href: string, text: string, key: string): PTObject => ({
  _type: 'block',
  _key: key,
  style: 'normal',
  markDefs: [{ _type: 'link', _key: `l-${key}`, href }],
  children: [
    { _type: 'span', _key: `a-${key}`, text: 'Read ', marks: [] },
    { _type: 'span', _key: `b-${key}`, text, marks: [`l-${key}`] },
    { _type: 'span', _key: `c-${key}`, text: ' first', marks: [] },
  ],
});
const entry: Entry = {
  id: 'e1',
  type: 'post',
  slug: 'hello',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 'Hello',
  body: [
    linked('/about/', 'about us', 'k1'),
    linked('/blog/plan/', 'the plan', 'k2'),
    linked('/new/', 'the new page', 'k3'),
    linked('https://other.test/a', 'elsewhere', 'k4'),
    { _type: 'sectionColumns', _key: 'cols', columns: [{ blocks: [linked('/about/', 'in a column', 'k5')] }, { blocks: [] }], settings: { anchorId: 'cols' } },
  ],
  seo: {},
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
};

const readOnly: Entry = { ...entry, status: 'published' };

// What the server knows of the links the entry was saved with. /new/ is not among them.
const SAVED: EntryLink[] = [
  { href: '/about/', state: 'published', path: '/about/', entry_id: 'a', title: 'About us', type: 'page', lang: 'en' },
  { href: '/blog/plan/', state: 'draft', path: '/blog/plan/', entry_id: 'p', title: 'The plan', type: 'post', lang: 'en' },
  { href: 'https://other.test/a', state: 'external' },
];

let asked: string[] = [];
let answers: Record<string, EntryLink | number> = {};
let unmount = async () => {};

beforeEach(() => {
  asked = [];
  answers = { '/new/': { href: '/new/', state: 'no_entry' } };
  localStorage.clear();
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0]) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.origin !== 'http://localhost') asked.push(url.href);
      if (url.pathname.endsWith('/live-preview')) return Response.json({ detail: 'no preview' }, { status: 404 });
      if (url.pathname.endsWith('/entries/e1/links')) {
        asked.push('links');
        return Response.json({ data: SAVED.map((link) => ({ field: 'body', ...link })), total: SAVED.length, complete: true });
      }
      if (url.pathname.endsWith('/entries/link-target')) {
        const href = url.searchParams.get('href') ?? '';
        asked.push(href);
        const answer = answers[href] ?? 500;
        return typeof answer === 'number' ? Response.json({ detail: 'boom' }, { status: answer }) : Response.json({ data: answer });
      }
      return Response.json({ data: [], total: 0 });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(async () => {
  await unmount();
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const wait = (ms: number) => act(async () => new Promise((resolve) => setTimeout(resolve, ms)));

async function mount(shown: Entry = entry, role: Parameters<typeof profileFor>[0] = 'editor') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor(role));
  client.setQueryData(preferencesQuery.queryKey, {});
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(siteQuery.queryKey, {
    name: 'Site',
    site_url: 'http://site.test',
    timezone: 'UTC',
    effective_render_mode: 'live',
    automatic_publishing: true,
    languages: [
      { code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true },
      { code: 'he', name: 'Hebrew', direction: 'rtl', url_prefix: 'he', is_default: false },
    ],
  });
  const root = createRootRoute();
  const page = createRoute({ getParentRoute: () => root, path: '/', component: () => <EntryEditor entry={shown} openSeo={false} onReload={() => {}} /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
  await router.load();
  const mounted = createRoot(document.body.appendChild(document.createElement('div')));
  const slots = Object.fromEntries(['lead', 'crumb', 'status', 'action'].map((name) => [name, document.body.appendChild(document.createElement('div'))]));
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <SlotContext.Provider value={slots}>
          <RouterProvider router={router} />
        </SlotContext.Provider>
      </QueryClientProvider>,
    ),
  );
  await wait(60);
  unmount = () => act(async () => mounted.unmount());
}

function find<T extends Element = HTMLElement>(sel: string): T {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
}
function link(text: string): HTMLElement {
  const el = [...document.querySelectorAll<HTMLElement>('.pt-editor a')].find((a) => a.textContent === text);
  if (!el) throw new Error(`no link ${text}`);
  return el;
}
// The card's lines, or null when it is closed.
const card = () => {
  const el = document.querySelector('.ed-link-card[data-open]');
  return el && [...el.querySelectorAll('p')].map((p) => p.textContent.trim());
};
const pointer = (type: string, target: Element, pointerType = 'mouse') =>
  act(async () => void target.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, pointerType })));
const hover = (target: Element) => pointer('pointerover', target);
// Puts the caret in an element's text, as a click or an arrow key does.
async function caret(target: Element) {
  await act(async () => {
    target.closest<HTMLElement>('.ProseMirror')?.focus();
    document.getSelection()?.collapse(target.firstChild, 2);
    document.dispatchEvent(new Event('selectionchange'));
  });
}
// Whether the browser goes on to follow a clicked link. A key's click has detail 0.
async function click(target: Element, detail = 1) {
  const event = new MouseEvent('click', { bubbles: true, cancelable: true, detail });
  await act(async () => void target.dispatchEvent(event));
  return !event.defaultPrevented;
}
// The events of a tap in a browser's order. A touch leaves the page when it ends.
async function tap(target: Element, held = 0) {
  await pointer('pointerover', target, 'touch');
  await pointer('pointerdown', target, 'touch');
  if (held) await wait(held);
  await pointer('pointerup', target, 'touch');
  await act(async () => {
    document.documentElement.dispatchEvent(new PointerEvent('pointerleave', { pointerType: 'touch' }));
    target.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, detail: 1 }));
  });
  return click(target);
}
async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 150 && !check(); i++) await wait(10);
  if (!check()) throw new Error(`timed out waiting for ${what}; the card: ${JSON.stringify(card())}`);
}
const opened = () => until(() => card() !== null && !card()?.includes('Checking…'), 'the card');
async function press(key: string, target: Element) {
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
  await act(async () => void target.dispatchEvent(event));
  return event;
}

test('the pointer on a link shows the title, status and address of the entry it leads to', async () => {
  await mount();
  await hover(link('about us'));
  expect(card()).toBeNull();
  await opened();
  expect(card()).toEqual(['About us Published', '/about/']);
  await hover(link('the plan'));
  await until(() => card()?.[0] === 'The plan Draft', 'the second card');
  expect(card()).toEqual(['The plan Draft', '/blog/plan/']);
  await hover(find('#title'));
  await until(() => card() === null, 'the card to close');
  await hover(link('in a column'));
  await opened();
  expect(card()?.[0]).toBe('About us Published');
  // Three cards, one request.
  expect(asked).toEqual(['links']);
});

test('the card stays while the pointer is on it', async () => {
  await mount();
  await hover(link('about us'));
  await opened();
  await hover(find('#title'));
  await hover(find('.ed-link-card'));
  await wait(300);
  expect(card()).not.toBeNull();
});

test('a press on the card closes it, to reach the text below, and leaves the focus in the text', async () => {
  await mount();
  await caret(link('about us'));
  await opened();
  const down = new MouseEvent('mousedown', { bubbles: true, cancelable: true });
  await pointer('pointerdown', find('.ed-link-card'), 'touch');
  await act(async () => void find('.ed-link-card').dispatchEvent(down));
  expect(down.defaultPrevented).toBe(true);
  expect(card()).toBeNull();
  expect(document.activeElement).toBe(find('.ProseMirror'));
});

test('closing a card keeps away the card of the pointer link and of the caret link', async () => {
  await mount();
  await caret(link('about us'));
  await hover(link('the plan'));
  await opened();
  await press('Escape', find('.ProseMirror'));
  await caret(link('about us'));
  await wait(600);
  expect(card()).toBeNull();
});

test('a card closed with a press, or with Escape after a tap, opens again when the caret comes back', async () => {
  const closings = [
    async () => {
      await hover(find('.ed-link-card'));
      await act(async () => void find('.ed-link-card').dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true })));
    },
    async () => void (await press('Escape', find('.ProseMirror'))),
  ];
  for (const [i, close] of closings.entries()) {
    await unmount();
    await mount(i === 0 ? entry : readOnly, i === 0 ? 'editor' : 'contributor');
    if (i === 0) await hover(link('about us'));
    else await tap(link('about us'));
    await caret(link('about us'));
    await opened();
    await close();
    expect(card()).toBeNull();
    await act(async () => find('#title').focus());
    await caret(link('about us'));
    await opened();
  }
});

test('a link that was drawn again no longer counts as the one under the pointer', async () => {
  await mount();
  const old = link('about us');
  await hover(old);
  await opened();
  await act(async () => old.replaceWith(old.cloneNode(true)));
  await caret(link('the plan'));
  await until(() => card()?.[0] === 'The plan Draft', 'the card of the caret link');
});

test('the card closes when the pointer leaves the window', async () => {
  await mount();
  await hover(link('about us'));
  await opened();
  await act(async () => void document.documentElement.dispatchEvent(new PointerEvent('pointerleave', { pointerType: 'mouse' })));
  await until(() => card() === null, 'the card to close');
});

test('Escape while the card is about to close closes it at once', async () => {
  await mount();
  await hover(link('about us'));
  await opened();
  await hover(find('#title'));
  expect((await press('Escape', find('#title'))).defaultPrevented).toBe(true);
  expect(card()).toBeNull();
  // The pointer had left the link, so it opens the card again.
  await hover(link('about us'));
  await opened();
});

test('the card follows its link when a box around the text scrolls', async () => {
  await mount();
  const box = find('.body-editor');
  box.style.overflow = 'auto';
  let top = 100;
  link('about us').getBoundingClientRect = () => new DOMRect(40, top, 60, 20);
  await hover(link('about us'));
  await opened();
  const place = () => find('.ed-link-card').parentElement?.style.transform;
  const before = place();
  top = 60;
  await act(async () => void box.dispatchEvent(new Event('scroll')));
  await until(() => place() !== before, 'the card to move');
});

test('a link that is not saved yet is looked up once', async () => {
  await mount();
  for (let i = 0; i < 2; i++) {
    await hover(link('the new page'));
    await opened();
    expect(card()).toEqual(['No entry at this address', '/new/', 'Visitors get “not found”, unless it is a list, a category or tag page, a file or a redirect.']);
    await hover(find('#title'));
    await until(() => card() === null, 'the card to close');
  }
  expect(asked).toEqual(['links', '/new/']);
});

test('another site shows its address only, and nothing asks that site', async () => {
  await mount();
  await hover(link('elsewhere'));
  await opened();
  expect(card()).toEqual(['https://other.test/a']);
  expect(asked).toEqual(['links']);
});

test('the caret opens the card and a screen reader hears it; Escape closes it and the focus stays in the text', async () => {
  await mount();
  await caret(link('about us'));
  await opened();
  const status = () => [...document.querySelectorAll('[role="status"]')].map((el) => el.textContent).join('|');
  expect(status()).toContain('About us Published/about/');
  const editor = find('.ProseMirror');
  expect(document.activeElement).toBe(editor);

  const escape = await press('Escape', editor);
  expect(card()).toBeNull();
  // An Escape that closed the card must not leave focus mode too.
  expect(escape.defaultPrevented).toBe(true);
  expect(document.activeElement).toBe(editor);
  expect(status()).not.toContain('About us');
  await caret(link('about us'));
  await wait(600);
  expect(card()).toBeNull();
  expect((await press('Escape', editor)).defaultPrevented).toBe(false);

  await caret(link('the plan'));
  await opened();
  expect(card()?.[0]).toBe('The plan Draft');
});

test('the card closes when the focus moves to a button beside the text', async () => {
  await mount();
  await caret(link('about us'));
  await opened();
  // The selection stays in the link when a button takes the focus.
  const button = find('.body-editor').appendChild(document.createElement('button'));
  await act(async () => button.focus());
  await until(() => card() === null, 'the card to close');
});

test('a selection opens the card when it has text of the link only', async () => {
  await mount({ ...entry, body: [linked('/about/', 'us and us', 'k1')] });
  const inside = link('us and us').firstChild;
  const before = link('us and us').closest('p')?.firstElementChild?.firstChild;
  if (!before || !inside) throw new Error('no text around the link');
  const select = async (from: number, to: number) => {
    await act(async () => {
      find('.ProseMirror').focus();
      document.getSelection()?.setBaseAndExtent(before, from, inside, to);
      document.dispatchEvent(new Event('selectionchange'));
    });
    await wait(600);
    return document.getSelection()?.toString();
  };
  // The link has this text too, further on.
  expect(await select(4, 2)).toBe(' us');
  expect(card()).toBeNull();
  // The whole link, as the editor selects it after a double click.
  expect(await select(5, 9)).toBe('us and us');
  await until(() => card()?.[0] === 'About us Published', 'the card');
});

test('typing in a link closes the card and asks nothing', async () => {
  await mount();
  const type = (target: Element) => act(async () => void target.dispatchEvent(new InputEvent('beforeinput', { bubbles: true, cancelable: true, inputType: 'insertText', data: 'x' })));
  // Typing that starts before the card is there keeps it away.
  await caret(link('the new page'));
  for (let i = 0; i < 5; i++) {
    await type(find('.ProseMirror'));
    await caret(link('the new page'));
  }
  await wait(600);
  expect(card()).toBeNull();
  expect(asked).toEqual([]);

  await caret(link('about us'));
  await opened();
  await type(find('.ProseMirror'));
  expect(card()).toBeNull();
});

test('a check that failed says so', async () => {
  answers = {};
  await mount();
  await hover(link('the new page'));
  await opened();
  expect(card()).toEqual(['/new/', 'Could not check where this link leads.']);
});

test("an entry the caller may not open is not named, and a deleted one has its date", async () => {
  for (const [answer, want] of [
    [{ state: 'published', path: '/new/', restricted: true }, ["An entry you can't open Published", '/new/']],
    [{ state: 'not_public', restricted: true }, ["An entry you can't open", '/new/', "Visitors can't open it either."]],
    [{ state: 'deleted', path: '/new/', deleted_at: '2026-12-03T12:00:00Z' }, ['Deleted entry', '/new/', `Deleted on ${formatDate('2026-12-03T12:00:00Z')}.`]],
  ] satisfies [EntryLink, string[]][]) {
    answers = { '/new/': answer };
    await unmount();
    await mount();
    await hover(link('the new page'));
    await opened();
    expect(card()).toEqual(want);
  }
});

test('on a phone a tap puts the caret in the link, and where the text can only be read the first tap shows the card', async () => {
  await mount();
  await pointer('pointerover', link('about us'), 'touch');
  await pointer('pointerdown', link('about us'), 'touch');
  await caret(link('about us'));
  await opened();
  expect(card()?.[0]).toBe('About us Published');
  await unmount();

  await mount(readOnly, 'contributor');
  expect(find('.ProseMirror').getAttribute('contenteditable')).toBe('false');
  expect(await tap(link('about us'))).toBe(false);
  await opened();
  expect(card()?.[0]).toBe('About us Published');
});

// Safari on a phone does not focus a link that is tapped, so neither does this.
test('where the text can only be read the second tap follows the link, however long it takes', async () => {
  await mount(readOnly, 'contributor');
  expect(await tap(link('about us'), 300)).toBe(false);
  await opened();
  expect(await tap(link('about us'), 300)).toBe(true);
  expect(card()).not.toBeNull();

  expect(await tap(link('the plan'), 300)).toBe(false);
  await until(() => card()?.[0] === 'The plan Draft', 'the second card');
  await tap(document.body);
  await until(() => card() === null, 'the card to close');
});

test('where the text can only be read a tap on the card closes it at once', async () => {
  await mount(readOnly, 'contributor');
  await tap(link('about us'));
  await opened();
  await tap(find('.ed-link-card'));
  expect(card()).toBeNull();
});

test('Enter follows a link of a text that can only be read, after a touch too', async () => {
  await mount(readOnly, 'contributor');
  await tap(find('.ProseMirror p'));
  await act(async () => link('about us').focus());
  expect(await click(link('about us'), 0)).toBe(true);
  await opened();
  await press('Escape', link('about us'));
  expect(card()).toBeNull();
  expect(await click(link('about us'), 0)).toBe(true);
});

test('in a right-to-left entry the card starts at the right edge of the link', async () => {
  await mount({ ...entry, lang: 'he' });
  await hover(link('about us'));
  await opened();
  const popup = find('.ed-link-card');
  expect(popup.parentElement?.getAttribute('dir')).toBe('rtl');
  expect(popup.getAttribute('dir')).toBe('ltr');
});
