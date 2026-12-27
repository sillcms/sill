/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import type { Entry } from './entries';
import { ReferencedBy, TrashDialog } from './entry-references';
import { countText, linkedFrom, type Reference, type ReferencePage } from './references';
import { BUILT_IN_MODEL } from './test-content-model';

const realFetch = globalThis.fetch;
let unmount = async () => {};
afterEach(async () => {
  await unmount();
  unmount = async () => {};
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const page = (id: string, title: string, extra: Partial<Reference> = {}): Reference => ({ kind: 'entry', id, title, lang: 'en', type: 'page', status: 'published', ...extra });
const menu = (id: string, title: string): Reference => ({ kind: 'menu', id, title, lang: 'en', location: 'primary' });
const answer = (data: Reference[], extra: Partial<ReferencePage> = {}): ReferencePage => ({ data, total: data.length, restricted_entries: 0, restricted_menus: 0, complete: true, ...extra });

function entry(id: string, title: string): Entry {
  return {
    id,
    type: 'page',
    slug: id,
    lang: 'en',
    translation_group: `g-${id}`,
    status: 'published',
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

// Answers each entry's references in turn. The last answer repeats, and null never answers.
function backend(answers: Record<string, (ReferencePage | number | null)[]>) {
  const asked: string[] = [];
  const reply = async (input: string | URL | Request) => {
    const path = new URL(String(input), 'http://localhost').pathname.replace('/api/v1/admin', '');
    if (path === '/content-model') return Response.json({ data: BUILT_IN_MODEL });
    const id = /^\/entries\/([^/]+)\/references$/.exec(path)?.[1] ?? '';
    const left = answers[id] ?? [404];
    const next = left.length > 1 ? left.shift() : left[0];
    asked.push(id);
    if (next === null || next === undefined) return new Promise<Response>(() => {});
    return typeof next === 'number' ? Response.json({ detail: 'boom' }, { status: next }) : Response.json(next);
  };
  globalThis.fetch = Object.assign(reply, { preconnect: realFetch.preconnect });
  return asked;
}

async function mount(node: ReactNode) {
  const root = createRootRoute();
  const home = createRoute({ getParentRoute: () => root, path: '/', component: () => node });
  const router = createRouter({ routeTree: root.addChildren([home]), history: createMemoryHistory({ initialEntries: ['/'] }), origin: 'http://localhost' });
  await router.load();
  const mounted = createRoot(document.body.appendChild(document.createElement('div')));
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  );
  unmount = () => act(async () => mounted.unmount());
}

const text = () => document.body.textContent ?? '';
async function until(check: () => boolean, what: string) {
  for (let i = 0; i < 200 && !check(); i++) await act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
  if (!check()) throw new Error(`timed out waiting for ${what}: ${text()}`);
}
function button(label: string): HTMLButtonElement {
  const found = [...document.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no ${label} button in: ${text()}`);
  return found;
}
const links = () => [...document.querySelectorAll('a')].map((a) => `${a.textContent} ${a.getAttribute('href')}`);

const dialog = (entries: Entry[], onConfirm = () => {}) => <TrashDialog open entries={entries} onCancel={() => {}} onConfirm={onConfirm} />;
const contact = entry('contact', 'Contact');

test('the trash dialog names the menus and pages that link to the entry, and counts the others', async () => {
  backend({ contact: [answer([menu('m1', 'Main menu'), page('home', 'Home'), page('about', 'About', { status: 'draft', draft_only: true })], { restricted_entries: 2, restricted_menus: 1 })] });
  let confirmed = 0;
  await mount(dialog([contact], () => confirmed++));
  await until(() => text().includes('Main menu'), 'the references');
  expect(text()).toContain('Move “Contact” to the trash?');
  expect(text()).toContain('4 entries and 2 menus link to it');
  expect(links()).toEqual(['Main menu /menus/m1', 'Home /entries/home', 'About /entries/about']);
  expect(text()).toContain('Page · en · only in its unpublished changes');
  expect(text()).toContain("This includes 2 entries and 1 menu you can't open.");
  expect(confirmed).toBe(0);
  await act(async () => button('Move to trash').click());
  expect(confirmed).toBe(1);
});

test('the trash waits for the check, and stays possible when the check fails', async () => {
  backend({ contact: [null] });
  await mount(dialog([contact]));
  expect(text()).toContain('Checking what links to it…');
  expect(button('Move to trash').getAttribute('aria-disabled')).toBe('true');
  await unmount();

  backend({ contact: [500, answer([page('home', 'Home')])] });
  await mount(dialog([contact]));
  await until(() => text().includes('Could not check what links to it'), 'the failed check');
  expect(text()).not.toContain('No entry or menu links to it');
  expect(button('Move to trash').hasAttribute('aria-disabled')).toBe(false);
  expect(button('Move to trash').disabled).toBe(false);
  await act(async () => button('Check again').click());
  await until(() => text().includes('1 entry links to it'), 'the second check');
});

test('entries that go to the trash together do not warn about each other', async () => {
  const about = entry('about', 'About');
  const team = entry('team', 'Team');
  backend({
    contact: [answer([page('about', 'About'), page('home', 'Home')])],
    about: [answer([page('contact', 'Contact')])],
    team: [answer([])],
  });
  await mount(dialog([contact, about, team]));
  await until(() => text().includes('Home'), 'the references');
  expect(text()).toContain('Move 3 entries to the trash?');
  expect([...document.querySelectorAll('h3')].map((h) => h.textContent)).toEqual(['1 entry links to “Contact”']);
  expect(links()).toEqual(['Home /entries/home']);
});

test('while older entries are being indexed, neither place says that nothing links here', async () => {
  backend({ contact: [answer([], { complete: false })] });
  await mount(
    <>
      <ReferencedBy entry={contact} id="refs" />
      {dialog([contact])}
    </>,
  );
  await until(() => text().split('so more may link here').length === 3, 'the note in both places');
  expect(text()).not.toMatch(/No entry or menu links/);
});

test('the details show who links here, and how many more there are', async () => {
  backend({ contact: [answer([menu('m1', 'Main menu'), page('home', 'Home')], { total: 140 })] });
  await mount(<ReferencedBy entry={contact} id="refs" />);
  await until(() => text().includes('139 entries and 1 menu'), 'the count');
  expect(links()).toEqual(['Main menu /menus/m1', 'Home /entries/home']);
  expect(text()).toContain('And 138 more.');
});

test('a reader who may open none of them still learns how many there are', async () => {
  backend({ contact: [answer([], { restricted_entries: 1 })] });
  await mount(<ReferencedBy entry={contact} id="refs" />);
  await until(() => text().includes('1 entry'), 'the count');
  expect(text()).toContain("This includes 1 entry you can't open.");
});

test('countText and linkedFrom', () => {
  expect(countText({ entries: 0, menus: 0 })).toBe('');
  expect(countText({ entries: 1, menus: 0 })).toBe('1 entry');
  expect(countText({ entries: 0, menus: 3 })).toBe('3 menus');
  expect(linkedFrom(answer([page('a', 'A'), page('b', 'B')]), ['a'])).toMatchObject({ total: 1, all: { entries: 1, menus: 0 }, checked: undefined });
  expect(linkedFrom(answer([page('a', 'A'), page('b', 'B')], { total: 5 }), ['a'])).toMatchObject({ total: 1, all: { entries: 1, menus: 0 }, checked: { rows: 2, of: 5 } });
});

// The API answers with the first 100, so selected entries past them can't be
// taken out of the count.
test('the trash of several entries says when not every link was checked', async () => {
  const about = entry('about', 'About');
  backend({
    contact: [answer([page('about', 'About'), page('home', 'Home')], { total: 140 })],
    about: [answer([page('contact', 'Contact')], { total: 120 })],
  });
  await mount(dialog([contact, about]));
  await until(() => text().includes('Home'), 'the references');
  expect([...document.querySelectorAll('h3')].map((h) => h.textContent)).toEqual(['At least 1 entry links to “Contact”', 'More may link to “About”']);
  expect(text()).toContain('Only the first 2 of 140 were checked against your selection.');
  expect(text()).not.toContain('139');
  expect(text()).not.toMatch(/No (other )?entry or menu links/);
});

test('one entry counts every link, also past the first 100', async () => {
  backend({ contact: [answer([page('home', 'Home')], { total: 140 })] });
  await mount(dialog([contact]));
  await until(() => text().includes('140 entries link to it'), 'the count');
  expect(text()).toContain('And 139 more.');
  expect(text()).not.toContain('were checked');
});
