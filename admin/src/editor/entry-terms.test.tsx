/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { FormProvider, useForm } from 'react-hook-form';
import type { Profile } from '../api';
import { type ContentModel, contentModelQuery } from '../content-model';
import type { Entry } from '../entries';
import { profileFor } from '../test-capabilities';
import { BUILT_IN_MODEL, TAXONOMY_MODEL } from '../test-content-model';
import { Details } from './Details';
import { type EntryFormValues, formValues } from './form';
import { canPickTags } from './view';

// The editor's details over an API that keeps the entry's terms, so closing
// the editor and opening it again reads what was saved.

const realFetch = globalThis.fetch;
type Row = { id: string; taxonomy: string; name: string; parent_id?: string };
let existing: Row[] = [];
let onEntry: string[] = [];
let sent: { request: string; body: unknown }[] = [];
let close = async () => {};

const entryOf = (type: string): Entry => ({
  id: 'e1',
  type,
  slug: 's',
  lang: 'en',
  translation_group: 'g1',
  status: 'draft',
  title: 't',
  body: [],
  seo: {},
  created_at: '2026-12-01T09:00:00Z',
  updated_at: '2026-12-01T09:00:00Z',
  version: 1,
  translation_status: 'done',
  source_changed: false,
  comments_closed: false,
  excerpt: '',
});

beforeEach(() => {
  existing = [
    { id: 'news', taxonomy: 'category', name: 'News' },
    { id: 'release', taxonomy: 'tag', name: 'Release' },
    { id: 'climate', taxonomy: 'topic', name: 'Climate' },
    { id: 'policy', taxonomy: 'topic', name: 'Policy', parent_id: 'climate' },
    { id: 'north', taxonomy: 'area', name: 'North' },
  ];
  onEntry = ['news', 'release'];
  sent = [];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      const method = init?.method ?? 'GET';
      const path = url.pathname.replace('/api/v1/admin', '');
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      sent.push({ request: `${method} ${path}`, body });
      if (path === '/terms' && method === 'POST') {
        const made = { id: body.slug, taxonomy: body.taxonomy, name: body.name };
        existing.push(made);
        return Response.json({ data: made }, { status: 201 });
      }
      if (path === '/terms') {
        const data = existing.filter((t) => t.taxonomy === url.searchParams.get('taxonomy'));
        return Response.json({ data, total: data.length });
      }
      if (path === '/site') {
        return Response.json({
          data: {
            name: 'Site',
            site_url: 'https://example.org',
            timezone: 'UTC',
            languages: [
              { code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true, home: { type: 'page', slug: 'front' } },
              { code: 'de', name: 'Deutsch', direction: 'ltr', url_prefix: 'deutsch', is_default: false },
            ],
          },
        });
      }
      if (path === '/entries/e1/terms') {
        if (method === 'PUT') onEntry = body.term_ids;
        return Response.json({ data: existing.filter((t) => onEntry.includes(t.id)), version: onEntry.join(',') });
      }
      return Response.json({ data: [] });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(async () => {
  await close();
  close = async () => {};
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 30)));

function Editor({ entry, who }: { entry: Entry; who: Profile }) {
  const form = useForm<EntryFormValues>({ defaultValues: formValues(entry) });
  return (
    <FormProvider {...form}>
      <Details entry={entry} readOnly={false} slugHelp="" onSlugEdit={() => {}} onSchedule={undefined} canPickTags={canPickTags(who)} />
    </FormProvider>
  );
}

// Opens the editor as a fresh page load would: nothing but the model is cached.
async function open(type: string, role: Profile['role'] = 'editor', model: ContentModel = TAXONOMY_MODEL, entry: Entry = entryOf(type)) {
  await close();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(contentModelQuery.queryKey, model);
  const host = document.body.appendChild(document.createElement('div'));
  const mounted = createRoot(host);
  close = async () => {
    await act(async () => mounted.unmount());
    host.remove();
  };
  await act(async () =>
    mounted.render(
      <QueryClientProvider client={client}>
        <Editor entry={entry} who={profileFor(role)} />
      </QueryClientProvider>,
    ),
  );
  await settle();
}

const all = (selector: string) => [...document.querySelectorAll<HTMLElement>(selector)];
const labels = () => all('#entry-details dt').map((dt) => dt.textContent);
function row(label: string): HTMLElement {
  const dd = all('#entry-details dt').find((dt) => dt.textContent === label)?.nextElementSibling;
  if (!(dd instanceof HTMLElement)) throw new Error(`no ${label} row`);
  return dd;
}
const chips = (label: string) => [...row(label).querySelectorAll('.ui-chip')].map((c) => c.textContent);
async function click(name: string) {
  const el = all('button').find((b) => (b.getAttribute('aria-label') ?? b.textContent) === name);
  if (!el) throw new Error(`no ${name} button`);
  await act(async () => el.click());
  await settle();
}
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
async function find(text: string) {
  const input = document.querySelector<HTMLInputElement>('.ed-tag-pop input');
  if (!input) throw new Error('no picker is open');
  await act(async () => {
    input.value = text;
    // React skips an input event whose value its tracker already holds.
    if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue(`not ${text}`);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

const BEFORE = ['Slug', 'Excerpt', 'Publish date', 'Author', 'Categories', 'Tags', 'Cover image'];

test('the slug row shows the whole public address and links it for a live entry', async () => {
  const german = { ...entryOf('post'), lang: 'de', status: 'published' as const };
  await open('post', 'editor', TAXONOMY_MODEL, german);
  const address = row('Slug').querySelector('a');
  expect(address?.textContent).toBe('https://example.org/deutsch/posts/s/');
  expect(address?.getAttribute('href')).toBe('https://example.org/deutsch/posts/s/');
  expect(address?.getAttribute('target')).toBe('_blank');

  await open('post');
  expect(row('Slug').textContent).toContain('https://example.org/posts/s/');
  expect(row('Slug').querySelector('a')).toBeNull();

  await open('page', 'editor', TAXONOMY_MODEL, { ...entryOf('page'), slug: 'front', status: 'published' });
  expect(row('Slug').querySelector('a')?.textContent).toBe('https://example.org/');

  await open('page', 'editor', TAXONOMY_MODEL, { ...entryOf('page'), slug: 'home' });
  expect(row('Slug').textContent).toContain('https://example.org/');
  expect(row('Slug').textContent).not.toContain('https://example.org/home/');

  await open('post', 'editor', TAXONOMY_MODEL, {
    ...entryOf('post'),
    slug: 'draft-slug',
    status: 'published',
    has_draft: true,
    live: { title: 't', slug: 'live-slug', body: [], seo: {}, excerpt: '', comments_closed: false },
  });
  expect(row('Slug').querySelector('a')?.textContent).toBe('https://example.org/posts/live-slug/');
});

test('without a declared taxonomy the editor has the rows it always had', async () => {
  for (const model of [BUILT_IN_MODEL, { ...BUILT_IN_MODEL, taxonomies: [] }]) {
    await open('post', 'editor', model);
    expect(labels()).toEqual(BEFORE);
    expect(chips('Categories')).toEqual(['News']);
    expect(chips('Tags')).toEqual(['Release']);
  }
});

test('the editor has a picker for each taxonomy that covers the type, after Tags', async () => {
  await open('post');
  expect(labels()).toEqual(['Slug', 'Excerpt', 'Publish date', 'Author', 'Categories', 'Tags', 'Topics', 'Areas', 'Cover image']);
  await open('event');
  expect(labels()).toEqual(['Slug', 'Excerpt', 'Publish date', 'Author', 'Categories', 'Tags', 'Topics', 'Cover image']);
  await open('page');
  expect(labels()).toEqual(BEFORE);
});

test('topics added, created and removed are there after a reload, and the other terms stay', async () => {
  await open('post');
  await click('Add a topic');
  expect(document.querySelector('.ed-tag-pop input')?.getAttribute('aria-label')).toBe('Find or create a topic');
  // A nested taxonomy lists its terms as a tree.
  expect(all('.ed-tag-pop li button').map((b) => [b.textContent, b.style.paddingInlineStart])).toEqual([['Climate', ''], ['Policy', '22px']]);
  await click('Policy');
  await click('Add a topic');
  await find('Energy use');
  await click('Create “Energy use”');
  expect(sent.find((s) => s.request === 'POST /terms')?.body).toEqual({ taxonomy: 'topic', lang: 'en', name: 'Energy use', slug: 'energy-use' });
  await open('post');
  expect(chips('Topics')).toEqual(['Policy', 'Energy use']);
  await click('Remove Policy');
  await open('post');
  expect(chips('Topics')).toEqual(['Energy use']);
  expect(chips('Categories')).toEqual(['News']);
  expect(chips('Tags')).toEqual(['Release']);
  expect(onEntry).toEqual(['news', 'release', 'energy-use']);
});

test('the article fits a name that starts with a vowel', async () => {
  await open('post');
  await click('Add an area');
  expect(document.querySelector('.ed-tag-pop input')?.getAttribute('placeholder')).toBe('Find or create an area');
});

test("a user without terms:manage sees the entry's topics and can only remove them", async () => {
  onEntry = ['news', 'climate'];
  await open('post', 'author');
  expect(chips('Topics')).toEqual(['Climate']);
  expect(row('Areas').textContent).toBe('No areas');
  expect(all('.ed-add')).toEqual([]);
  expect(sent.map((s) => s.request)).not.toContain('GET /terms');
  await click('Remove Climate');
  expect(row('Topics').textContent).toBe('No topics');
  expect(onEntry).toEqual(['news']);
});
