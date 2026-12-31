/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider, useBlocker } from '@tanstack/react-router';
import { act, type ReactNode, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from '../api';
import { contentModelQuery } from '../content-model';
import { type EntryInput, entryKeys } from '../entries';
import { profileFor } from '../test-capabilities';
import { Route as NewEntryRoute } from '../routes/_app/entries/new';
import { siteQuery } from '../nav';
import { ContentLanguage } from '../shell/Shell';
import { BUILT_IN_MODEL, EVENT_FIELDS, EVENT_MODEL, EVENT_TYPE, field } from '../test-content-model';
import { toastManager } from '../toast';
import { NewEntryForm } from './NewEntryForm';

const realFetch = globalThis.fetch;
let posts: EntryInput[] = [];
let typists: (string | null)[] = [];
let signedInAs = 'u1';
let taken: string[] = [];
let refuse: { field: string; message: string } | undefined;
let hold: Promise<void> | undefined;
type Shown = Parameters<typeof toastManager.add>[0];
let toasts: Shown[] = [];
const realAdd = toastManager.add;
beforeEach(() => {
  toasts = [];
  toastManager.add = (options) => {
    toasts.push(options);
    return options.id ?? '';
  };
  posts = [];
  typists = [];
  signedInAs = 'u1';
  taken = [];
  refuse = undefined;
  hold = undefined;
  globalThis.fetch = Object.assign(
    async (_input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      if (init?.method !== 'POST') return Response.json({ data: [], total: 0 });
      const sent: EntryInput = JSON.parse(String(init.body));
      posts.push(sent);
      const typist = new Headers(init.headers).get('X-CMS-User');
      typists.push(typist);
      await hold;
      if (typist !== signedInAs) return Response.json({ detail: 'This was typed as another user, so it was not saved.', code: 'user_changed' }, { status: 409 });
      if (taken.includes(sent.slug)) return Response.json({ detail: 'an entry with this type, language and slug already exists' }, { status: 409 });
      if (refuse) return Response.json({ detail: refuse.message, errors: [refuse] }, { status: 422 });
      return Response.json({ data: { ...sent, id: 'new1', status: 'draft', version: 1 } }, { status: 201 });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(() => {
  toastManager.add = realAdd;
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));

async function mount(fields = EVENT_FIELDS, component?: () => ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(sessionQuery.queryKey, profileFor('editor'));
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
  const router = createRouter({
    routeTree: root.addChildren([
      createRoute({ getParentRoute: () => root, path: '/', component: component ?? (() => <NewEntryForm type={EVENT_TYPE} fields={fields} lang="en" />) }),
      createRoute({ getParentRoute: () => root, path: '/entries/$id', component: () => <p>Editor</p> }),
      createRoute({ getParentRoute: () => root, path: '/other', component: OtherEditor }),
      createRoute({ getParentRoute: () => root, path: '/slow', loader: () => slow, component: () => <p>Slow page</p> }),
    ]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
    origin: 'http://localhost',
  });
  await router.load();
  const mounted = createRoot(document.body.appendChild(document.createElement('div')));
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  );
  await settle();
  return {
    client,
    path: () => router.state.location.pathname,
    go: async (href: string) => {
      await act(async () => router.history.push(href));
      await settle();
    },
    unmount: () => act(async () => mounted.unmount()),
  };
}

// Another page with unsaved text: it keeps the person there until they agree to leave.
let slow: Promise<void> | undefined;
function OtherEditor() {
  const blocker = useBlocker({ shouldBlockFn: () => true, enableBeforeUnload: false, withResolver: true });
  return <p>{blocker.status === 'blocked' ? 'Other editor asks' : 'Other editor'}</p>;
}
// The page of the real route: the type in the address decides which form it shows.
function NewEntryPage() {
  const Page = NewEntryRoute.options.component;
  if (!Page) throw new Error('the new-entry route has no component');
  return (
    <ContentLanguage.Provider value="en">
      <Page />
    </ContentLanguage.Provider>
  );
}
const button = (label: string) => {
  const found = [...document.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!found) throw new Error(`no button ${label}`);
  return found;
};
async function press(label: string) {
  await act(async () => button(label).click());
  await settle();
}
function holdCreation(): () => Promise<void> {
  let release = () => {};
  hold = new Promise((resolve) => {
    release = resolve;
  });
  return async () => {
    release();
    await settle();
  };
}

function q<T extends HTMLElement>(sel: string): T {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
}
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
async function type(sel: string, value: string) {
  const input = q<HTMLInputElement>(sel);
  await act(async () => {
    input.value = value;
    if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue(`not ${value}`);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
async function create() {
  await act(async () => q('form').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })));
  await settle();
}
const errors = () => [...document.querySelectorAll('.ui-error')].map((e) => e.textContent);

test('a new entry asks for every missing field at once, then opens in the editor', async () => {
  const page = await mount([...EVENT_FIELDS, field('city', 'text', { required: true, default: 'Haifa' }), field('level_note', 'text', { required: true })]);
  expect(document.querySelector('h1')?.textContent).toBe('New event');
  await create();
  expect(errors()).toEqual(['Enter a title.', 'Venue is required', 'Level note is required']);
  expect(posts).toEqual([]);
  await type('input[name="title"]', 'Winter meetup');
  await type('#field-venue', 'Barn');
  await type('#field-level_note', 'x');
  await create();
  expect(posts).toEqual([{ type: 'event', lang: 'en', slug: 'winter-meetup', title: 'Winter meetup', body: [], seo: {}, fields: { venue: 'Barn', city: 'Haifa', level_note: 'x' } }]);
  expect(page.path()).toBe('/entries/new1');
  await page.unmount();
});

test('the title and text fields take the direction of the chosen language, also after it changes', async () => {
  let choose = (_lang: string) => {};
  function Chosen() {
    const [lang, setLang] = useState('he');
    choose = setLang;
    return <NewEntryForm type={EVENT_TYPE} fields={EVENT_FIELDS} lang={lang} />;
  }
  const page = await mount(EVENT_FIELDS, Chosen);
  const attrs = (sel: string) => [q(sel).getAttribute('lang'), q(sel).getAttribute('dir')];
  expect(attrs('input[name="title"]')).toEqual(['he', 'rtl']);
  expect(attrs('#field-venue')).toEqual(['he', 'rtl']);
  await act(async () => choose('en'));
  expect(attrs('input[name="title"]')).toEqual(['en', 'ltr']);
  expect(attrs('#field-venue')).toEqual(['en', 'ltr']);
  await page.unmount();
});

test('the fields are disabled while creation runs', async () => {
  let release = () => {};
  hold = new Promise((resolve) => {
    release = resolve;
  });
  const page = await mount([field('venue', 'text')]);
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  await create();
  expect(q<HTMLInputElement>('input[name="title"]').disabled).toBe(true);
  expect(q<HTMLInputElement>('#field-venue').disabled).toBe(true);
  release();
  await settle();
  expect(page.path()).toBe('/entries/new1');
  await page.unmount();
});

test('an entry created after the person left is offered in a toast, and their next page keeps its text', async () => {
  const release = holdCreation();
  const page = await mount();
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  await create();
  await page.go('/other');
  await press('Leave');
  expect(page.path()).toBe('/other');
  await release();
  expect(page.path()).toBe('/other');
  expect(document.body.textContent).toContain('Other editor');
  expect(toasts.map((t) => [t.description, t.actionProps?.children])).toEqual([['Created “Meetup” as a draft.', 'Open']]);
  const open = document.body.appendChild(document.createElement('div'));
  const action = createRoot(open);
  await act(async () => action.render(<button type="button" {...toasts[0]?.actionProps} />));
  await press('Open');
  // Opening it still asks the page that holds unsaved text.
  expect(page.path()).toBe('/other');
  expect(document.body.textContent).toContain('Other editor asks');
  await act(async () => action.unmount());
  await page.unmount();
});

test('an entry created after its author signed out is not shown to the next person on the tab', async () => {
  for (const next of [undefined, { ...profileFor('contributor'), id: 'u2' }]) {
    const release = holdCreation();
    const page = await mount();
    await type('input[name="title"]', 'Meetup');
    await type('#field-venue', 'Barn');
    await create();
    await page.go('/other');
    await press('Leave');
    await act(async () => {
      page.client.clear();
      if (next) page.client.setQueryData(sessionQuery.queryKey, next);
    });
    await release();
    expect(posts).toHaveLength(1);
    expect(page.client.getQueryData(entryKeys.detail('new1'))).toBeUndefined();
    expect(toasts).toEqual([]);
    await page.unmount();
    document.body.innerHTML = '';
    posts = [];
  }
});

test('an entry created while the next page loads does not take the person elsewhere', async () => {
  const release = holdCreation();
  let loaded = () => {};
  slow = new Promise((resolve) => {
    loaded = resolve;
  });
  const page = await mount();
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  await create();
  await page.go('/slow');
  await press('Leave');
  expect(q('h1').textContent).toBe('New event');
  await release();
  loaded();
  await settle();
  expect(page.path()).toBe('/slow');
  expect(toasts).toHaveLength(1);
  await page.unmount();
});

test('an entry created after the person opened a second new form leaves that form alone', async () => {
  const release = holdCreation();
  const page = await mount();
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  await create();
  await page.go('/entries/x');
  await press('Leave');
  await page.go('/');
  await type('input[name="title"]', 'Second');
  await release();
  expect(page.path()).toBe('/');
  expect(q<HTMLInputElement>('input[name="title"]').value).toBe('Second');
  await page.unmount();
});

test('a new entry of another type asks before the typed one is dropped', async () => {
  const page = await mount(EVENT_FIELDS, NewEntryPage);
  await page.go('/?type=event');
  await type('input[name="title"]', 'Meetup');
  await page.go('/?type=person');
  expect(q('h1').textContent).toBe('New event');
  expect(q<HTMLInputElement>('input[name="title"]').value).toBe('Meetup');
  await press('Stay');
  expect(q<HTMLInputElement>('input[name="title"]').value).toBe('Meetup');
  await page.go('/?type=person');
  await press('Leave');
  expect(q('h1').textContent).toBe('New person');
  await page.unmount();
});

test('a type that leaves the model does not take away the form and its text', async () => {
  const page = await mount(EVENT_FIELDS, NewEntryPage);
  await page.go('/?type=event');
  await type('input[name="title"]', 'Meetup');
  await act(async () => page.client.setQueryData(contentModelQuery.queryKey, BUILT_IN_MODEL));
  await settle();
  expect(q<HTMLInputElement>('input[name="title"]').value).toBe('Meetup');
  await page.unmount();
});

test('the form keeps the model it opened with', async () => {
  let removeVenue = () => {};
  function Harness() {
    const [shown, setShown] = useState(EVENT_FIELDS);
    useEffect(() => {
      removeVenue = () => setShown((current) => current.filter((f) => f.key !== 'venue'));
    }, []);
    return <NewEntryForm type={EVENT_TYPE} fields={shown} lang="en" />;
  }
  const page = await mount(EVENT_FIELDS, Harness);
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  await act(async () => removeVenue());
  await settle();
  expect(q<HTMLInputElement>('#field-venue').value).toBe('Barn');
  await create();
  expect(posts[0]?.fields).toMatchObject({ venue: 'Barn' });
  await page.unmount();
});

test('a rule of a field with chips puts the cursor in its input, not on a remove button', async () => {
  const options = [
    { value: 'go', label: 'Go' },
    { value: 'design', label: 'Design' },
  ];
  const page = await mount([field('topics', 'multiselect', { options, max_items: 1, default: ['go', 'design'] })]);
  await type('input[name="title"]', 'Meetup');
  await create();
  expect(errors()).toEqual(['Topics must have at most 1 item']);
  expect(document.activeElement?.tagName).toBe('INPUT');
  await page.unmount();
});

test('a refused value is named under its field and what was typed stays', async () => {
  refuse = { field: 'fields.venue', message: 'Venue is already used by another entry in this language' };
  const page = await mount();
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  await create();
  expect(errors()).toEqual(['Venue is already used by another entry in this language']);
  expect(q<HTMLInputElement>('#field-venue').value).toBe('Barn');
  expect(page.path()).toBe('/');
  await page.unmount();
});

test('a value refused after a slow answer takes focus, once its field can be typed in again', async () => {
  refuse = { field: 'fields.venue', message: 'Venue is already used by another entry in this language' };
  const release = holdCreation();
  const page = await mount();
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  await create();
  expect(q<HTMLInputElement>('#field-venue').disabled).toBe(true);
  await release();
  expect(errors()).toEqual(['Venue is already used by another entry in this language']);
  expect(document.activeElement?.id).toBe('field-venue');
  await page.unmount();
});

test('a title used before still gets an address of its own', async () => {
  taken = ['meetup'];
  const page = await mount();
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  await create();
  expect(posts.map((p) => p.slug)).toEqual(['meetup', expect.stringMatching(/^meetup-[a-z0-9]{6}$/)]);
  expect(page.path()).toBe('/entries/new1');
  await page.unmount();
});

test('an entry typed before another tab signed in as someone else is refused, and the text stays', async () => {
  const page = await mount();
  await type('input[name="title"]', 'Meetup');
  await type('#field-venue', 'Barn');
  signedInAs = 'u2';
  await create();
  expect(typists).toEqual(['u1']);
  expect(document.body.textContent).toContain('This was typed as another user');
  expect(q<HTMLInputElement>('#field-venue').value).toBe('Barn');
  expect(page.path()).toBe('/');
  await page.unmount();
});
