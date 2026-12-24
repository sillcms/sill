/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router';
import { act, type ReactNode, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { sessionQuery } from '../api';
import { contentModelQuery } from '../content-model';
import type { EntryInput } from '../entries';
import { profileFor } from '../test-capabilities';
import { EVENT_FIELDS, EVENT_MODEL, EVENT_TYPE, field } from '../test-content-model';
import { NewEntryForm } from './NewEntryForm';

const realFetch = globalThis.fetch;
let posts: EntryInput[] = [];
let typists: (string | null)[] = [];
let signedInAs = 'u1';
let taken: string[] = [];
let refuse: { field: string; message: string } | undefined;
let hold: Promise<void> | undefined;
beforeEach(() => {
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
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));

async function mount(fields = EVENT_FIELDS, component?: () => ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  client.setQueryData(sessionQuery.queryKey, profileFor('editor'));
  const root = createRootRoute();
  const router = createRouter({
    routeTree: root.addChildren([
      createRoute({ getParentRoute: () => root, path: '/', component: component ?? (() => <NewEntryForm type={EVENT_TYPE} fields={fields} lang="en" />) }),
      createRoute({ getParentRoute: () => root, path: '/entries/$id', component: () => <p>Editor</p> }),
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
  return { path: () => router.state.location.pathname, unmount: () => act(async () => mounted.unmount()) };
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
  expect(posts).toEqual([{ type: 'event', lang: 'en', slug: 'winter-meetup', title: 'Winter meetup', body: [], seo: {}, fields: { venue: 'Barn', level_note: 'x' } }]);
  expect(page.path()).toBe('/entries/new1');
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
