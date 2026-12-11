/// <reference types="bun" />
import { MutationObserver, QueryClient } from '@tanstack/react-query';
import { expect, test } from 'bun:test';
import {
  type AdminTerm,
  addEntryTerm,
  createEntryTerm,
  entryTermsWrite,
  fetchEveryTerm,
  newTermInput,
  pickerOptions,
  removeEntryTerm,
  selectionLanguage,
  termNamed,
  termTree,
  withTags,
  withTaxonomy,
} from './terms';

function term(id: string, parent_id?: string): AdminTerm {
  const t: AdminTerm = {
    id,
    taxonomy: 'category',
    lang: 'en',
    slug: id,
    name: id,
    description: '',
    seo: {},
    translation_group: id,
    created_at: '',
    updated_at: '',
    position: 0,
    entry_count: 0,
    languages: ['en'],
    search_appearance: { own_title: false, own_description: false, noindex: false },
  };
  if (parent_id) t.parent_id = parent_id;
  return t;
}

test('children follow their parent in list order', () => {
  const rows = termTree([term('news'), term('world', 'news'), term('sport'), term('local', 'news'), term('city', 'local')]);
  expect(rows.map((r) => `${r.term.id}:${r.depth}`)).toEqual(['news:0', 'world:1', 'local:1', 'city:2', 'sport:0']);
});

test('a term whose parent is not in the list is shown at the top level', () => {
  const rows = termTree([term('world', 'news'), term('sport')]);
  expect(rows.map((r) => `${r.term.id}:${r.depth}`)).toEqual(['world:0', 'sport:0']);
});

test('fetchEveryTerm reads every page up to the total', async () => {
  const all = Array.from({ length: 250 }, (_, i) => term(`t${i}`));
  const offsets: string[] = [];
  const fetcher = async (url: string) => {
    const q = new URL(url, 'http://x').searchParams;
    offsets.push(q.get('offset') ?? '');
    const offset = Number(q.get('offset'));
    const page = all.slice(offset, offset + Number(q.get('limit')));
    return new Response(JSON.stringify({ data: page, total: all.length }), { status: 200 });
  };
  const got = await fetchEveryTerm('category', 'en', undefined, fetcher);
  expect(got.map((t) => t.id)).toEqual(all.map((t) => t.id));
  expect(offsets).toEqual(['0', '100', '200']);
});

test('withTags keeps the entry categories and replaces its tags', () => {
  const current = [
    { id: 'c1', taxonomy: 'category' as const },
    { id: 't1', taxonomy: 'tag' as const },
  ];
  expect(withTags(current, ['t2', 't3'])).toEqual(['c1', 't2', 't3']);
  expect(withTags(current, [])).toEqual(['c1']);
});

test('withTaxonomy keeps the entry tags and replaces its categories', () => {
  const current = [
    { id: 'c1', taxonomy: 'category' as const },
    { id: 't1', taxonomy: 'tag' as const },
    { id: 'c2', taxonomy: 'category' as const },
  ];
  expect(withTaxonomy(current, 'category', ['c2'])).toEqual(['t1', 'c2']);
  expect(withTaxonomy(current, 'category', [])).toEqual(['t1']);
});

test('newTermInput makes the slug from the name and sets no parent', () => {
  expect(newTermInput('tag', 'en', '  Brand new tag ')).toEqual({
    taxonomy: 'tag',
    lang: 'en',
    name: 'Brand new tag',
    slug: 'brand-new-tag',
  });
});

test('termNamed matches a name without regard to case or spaces', () => {
  const terms = [term('news'), term('sport')];
  expect(termNamed(terms, ' NEWS ')?.id).toBe('news');
  expect(termNamed(terms, 'new')).toBeUndefined();
  expect(termNamed(terms, '  ')).toBeUndefined();
});

type Call = { method: string; url: string; body?: unknown };

// A fake API holding one entry's terms; it records every request.
function fakeEntryApi(terms: { id: string; taxonomy: 'category' | 'tag' }[]) {
  const calls: Call[] = [];
  let stored = terms;
  const fetcher = async (url: string, init: RequestInit) => {
    const method = init.method ?? 'GET';
    const body = init.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method, url, body });
    if (method === 'POST' && url.endsWith('/terms')) {
      return new Response(JSON.stringify({ data: { id: 'new', taxonomy: body.taxonomy } }), { status: 201 });
    }
    if (method === 'PUT') {
      if (new Set(body.term_ids).size !== body.term_ids.length) return new Response('{}', { status: 422 });
      stored = body.term_ids.map((id: string) => ({ id, taxonomy: id.startsWith('c') ? 'category' : 'tag' }));
    }
    return new Response(JSON.stringify({ data: stored }), { status: 200 });
  };
  return { calls, fetcher, stored: () => stored };
}

test('addEntryTerm reads the terms and PUTs them with the term added', async () => {
  const api = fakeEntryApi([
    { id: 'c1', taxonomy: 'category' },
    { id: 't1', taxonomy: 'tag' },
  ]);
  const got = await addEntryTerm('e1', 't2', api.fetcher);
  expect(api.calls.map((c) => `${c.method} ${c.url}`)).toEqual([
    'GET /api/v1/admin/entries/e1/terms',
    'PUT /api/v1/admin/entries/e1/terms',
  ]);
  expect(api.calls[1]?.body).toEqual({ term_ids: ['c1', 't1', 't2'] });
  expect(got.map((t) => t.id)).toEqual(['c1', 't1', 't2']);
});

test('addEntryTerm does not write an entry that already has the term', async () => {
  const api = fakeEntryApi([
    { id: 'c1', taxonomy: 'category' },
    { id: 't1', taxonomy: 'tag' },
  ]);
  const got = await addEntryTerm('e1', 't1', api.fetcher);
  expect(api.calls.map((c) => c.method)).toEqual(['GET']);
  expect(got.map((t) => t.id)).toEqual(['c1', 't1']);
});

test('addEntryTerm sends no PUT when the read fails', async () => {
  const calls: string[] = [];
  const fetcher = async (_url: string, init: RequestInit) => {
    calls.push(init.method ?? 'GET');
    return new Response('{"title":"gone"}', { status: 404, headers: { 'content-type': 'application/problem+json' } });
  };
  await expect(addEntryTerm('e1', 't1', fetcher)).rejects.toThrow();
  expect(calls).toEqual(['GET']);
});

test('createEntryTerm creates the term, then adds it to the entry', async () => {
  const api = fakeEntryApi([{ id: 't1', taxonomy: 'tag' }]);
  await createEntryTerm('e1', newTermInput('tag', 'en', 'Brand new tag'), api.fetcher);
  expect(api.calls.map((c) => `${c.method} ${c.url}`)).toEqual([
    'POST /api/v1/admin/terms',
    'GET /api/v1/admin/entries/e1/terms',
    'PUT /api/v1/admin/entries/e1/terms',
  ]);
  expect(api.calls[0]?.body).toEqual({ taxonomy: 'tag', lang: 'en', name: 'Brand new tag', slug: 'brand-new-tag' });
  expect(api.stored().map((t) => t.id)).toEqual(['t1', 'new']);
});

test('removeEntryTerm reads the terms and PUTs them without the term', async () => {
  const api = fakeEntryApi([
    { id: 'c1', taxonomy: 'category' },
    { id: 't1', taxonomy: 'tag' },
  ]);
  await removeEntryTerm('e1', 'c1', api.fetcher);
  expect(api.calls.map((c) => c.method)).toEqual(['GET', 'PUT']);
  expect(api.stored().map((t) => t.id)).toEqual(['t1']);
});

// The category and tag pickers each run their own mutation; started together,
// the second must read the set the first one wrote, or its PUT drops that term.
test('overlapping term writes on one entry keep both terms', async () => {
  const api = fakeEntryApi([{ id: 'c1', taxonomy: 'category' }]);
  const slow = async (url: string, init: RequestInit) => {
    await Bun.sleep(5);
    return api.fetcher(url, init);
  };
  const client = new QueryClient();
  const write = () => new MutationObserver(client, entryTermsWrite('e1', slow));
  await Promise.all([write().mutate({ add: 'c2' }), write().mutate({ add: 't1' }), write().mutate({ remove: 'c1' })]);
  expect(api.stored().map((t) => t.id)).toEqual(['c2', 't1']);
});

test('selectionLanguage is the one language of the selection', () => {
  const langOf = { a: 'en', b: 'en', c: 'de' };
  expect(selectionLanguage(['a', 'b'], langOf)).toBe('en');
  expect(selectionLanguage(['a', 'c'], langOf)).toBeUndefined();
  expect(selectionLanguage(['a', 'x'], langOf)).toBeUndefined();
  expect(selectionLanguage([], langOf)).toBeUndefined();
});

test('pickerOptions offers nothing, not even Create, before the terms load', () => {
  expect(pickerOptions(undefined, 'tag', [], 'news')).toEqual({ options: [], create: undefined });
});

test('pickerOptions lists matching terms the entry lacks, categories as a tree', () => {
  const terms = [term('news'), term('world', 'news'), term('sport')];
  const got = pickerOptions(terms, 'category', ['sport'], '');
  expect(got.options.map((r) => `${r.term.id}:${r.depth}`)).toEqual(['news:0', 'world:1']);
  expect(got.create).toBeUndefined();
});

test('pickerOptions offers the existing term for a name in another case, and no create', () => {
  const got = pickerOptions([term('news'), term('sport')], 'tag', [], ' NEWS ');
  expect(got.options.map((r) => r.term.id)).toEqual(['news']);
  expect(got.create).toBeUndefined();
});

test('pickerOptions offers to create a name no term has', () => {
  const got = pickerOptions([term('news')], 'tag', [], '  brand new tag ');
  expect(got.options).toEqual([]);
  expect(got.create).toBe('brand new tag');
});

test('pickerOptions offers no create for a name the entry already has', () => {
  const got = pickerOptions([term('news')], 'tag', ['news'], 'news');
  expect(got.options).toEqual([]);
  expect(got.create).toBeUndefined();
});
