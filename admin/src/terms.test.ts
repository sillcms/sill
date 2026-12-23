/// <reference types="bun" />
import { MutationObserver, QueryClient } from '@tanstack/react-query';
import { expect, test } from 'bun:test';
import { ApiError, type Fetcher } from './api';
import { entryKeys } from './entries';
import {
  type AdminTerm,
  type Term,
  addEntryTerm,
  bulkDeleteTerms,
  bulkTranslateTerms,
  changeEntryTerms,
  createEntryTerm,
  entryTermsWrite,
  entryTermsKey,
  entryTermsWritten,
  fetchEveryTerm,
  isNoindex,
  mayRestoreFocus,
  moveTerms,
  newTermInput,
  pickerOptions,
  presentIds,
  removeEntryTerm,
  reorderTerms,
  selectionLanguage,
  seoText,
  termNamed,
  termSeo,
  termTree,
  translateTargets,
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

const oneTag: TermRow[] = [
  { id: 'c1', taxonomy: 'category' },
  { id: 't1', taxonomy: 'tag' },
];
const swapTags = new Map([['t1', false], ['t2', true]]);

// Commits the first PUT, then loses its answer.
function losing(api: ReturnType<typeof fakeEntryApi>, afterwards: () => void = () => {}): Fetcher {
  let lost = false;
  return async (url, init) => {
    const res = await api.fetcher(url, init);
    if (lost || init.method !== 'PUT' || !res.ok) return res;
    lost = true;
    afterwards();
    throw new TypeError('network connection lost');
  };
}

test('changeEntryTerms keeps the terms it was not asked to change', async () => {
  const api = fakeEntryApi([...oneTag, { id: 't9', taxonomy: 'tag' }]);
  await changeEntryTerms('e1', swapTags, api.fetcher);
  expect(api.stored().map((t) => t.id)).toEqual(['c1', 't9', 't2']);
  await changeEntryTerms('e1', swapTags, api.fetcher);
  expect(api.calls.map((c) => c.method)).toEqual(['GET', 'PUT', 'GET']);
});

test('changeEntryTerms finds a write whose answer was lost and does not repeat it', async () => {
  const api = fakeEntryApi(oneTag);
  const got = await changeEntryTerms('e1', swapTags, losing(api));
  expect(api.calls.map((c) => c.method)).toEqual(['GET', 'PUT', 'GET']);
  expect(got.map((t) => t.id)).toEqual(['c1', 't2']);
});

test('changeEntryTerms keeps a tag added elsewhere after its answer was lost', async () => {
  const api = fakeEntryApi(oneTag);
  const lost = losing(api, () => api.elsewhere([...api.stored(), { id: 't9', taxonomy: 'tag' }]));
  await changeEntryTerms('e1', swapTags, lost);
  expect(api.stored().map((t) => t.id)).toEqual(['c1', 't2', 't9']);
});

test('changeEntryTerms does not undo a newer change after its answer was lost', async () => {
  const api = fakeEntryApi(oneTag);
  const lost = losing(api, () => api.elsewhere(oneTag.slice(0, 1)));
  const err = await changeEntryTerms('e1', swapTags, lost).catch((e: unknown) => e);
  expect(String(err)).toContain('network connection lost');
  expect(api.stored().map((t) => t.id)).toEqual(['c1']);
});

test('changeEntryTerms reads back a retry whose answer was lost after a conflict', async () => {
  const api = fakeEntryApi(oneTag);
  const lost = losing(api);
  let raced = false;
  const fetcher: Fetcher = async (url, init) => {
    if (init.method === 'PUT' && !raced) {
      raced = true;
      api.elsewhere([...oneTag, { id: 't9', taxonomy: 'tag' }]);
    }
    return lost(url, init);
  };
  const got = await changeEntryTerms('e1', swapTags, fetcher);
  expect(got.map((t) => t.id)).toEqual(['c1', 't9', 't2']);
  expect(api.calls.map((c) => c.method)).toEqual(['GET', 'PUT', 'GET', 'PUT', 'GET']);
});

function recorder(status: number, body?: unknown) {
  const calls: { url: string; method: string | undefined; body: unknown; csrf: string | null }[] = [];
  const fetcher: Fetcher = async (url, init) => {
    calls.push({
      url,
      method: init.method,
      body: JSON.parse(String(init.body)),
      csrf: new Headers(init.headers).get('X-CMS-CSRF'),
    });
    return body === undefined
      ? new Response(null, { status })
      : new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
  };
  return { calls, fetcher };
}

test('moveTerms posts every id in order with the CSRF header', async () => {
  const { calls, fetcher } = recorder(204);
  await moveTerms(['b', 'a', 'c'], fetcher);
  expect(calls).toEqual([{ url: '/api/v1/admin/terms/move', method: 'POST', body: { term_ids: ['b', 'a', 'c'] }, csrf: '1' }]);
});

test('bulkDeleteTerms posts the ids to bulk-delete', async () => {
  const { calls, fetcher } = recorder(204);
  await bulkDeleteTerms(['a', 'b'], fetcher);
  expect(calls.map((c) => [c.url, c.method, c.body])).toEqual([['/api/v1/admin/terms/bulk-delete', 'POST', { term_ids: ['a', 'b'] }]]);
});

test('bulkTranslateTerms sends the language and returns the created terms', async () => {
  const created = [term('a-de'), term('b-de')];
  const { calls, fetcher } = recorder(200, { data: created });
  expect(await bulkTranslateTerms(['a', 'b'], 'de', fetcher)).toEqual(created);
  expect(calls[0]?.body).toEqual({ term_ids: ['a', 'b'], lang: 'de' });
});

test('bulkTranslateTerms rejects with the server message on a slug conflict', async () => {
  const { fetcher } = recorder(409, { title: 'Conflict', status: 409, detail: 'slug "news" is taken in de' });
  const err = await bulkTranslateTerms(['a'], 'de', fetcher).catch((e: unknown) => e);
  expect(err).toBeInstanceOf(ApiError);
  expect(err instanceof ApiError && [err.status, err.message]).toEqual([409, 'slug "news" is taken in de']);
});

test('reorderTerms swaps a term with its neighbour', () => {
  const list = [term('a'), term('b'), term('c')];
  expect(reorderTerms(list, 'c', 'up')).toEqual(['a', 'c', 'b']);
  expect(reorderTerms(list, 'a', 'down')).toEqual(['b', 'a', 'c']);
});

test('reorderTerms returns null at either end', () => {
  const list = [term('a'), term('b')];
  expect(reorderTerms(list, 'a', 'up')).toBeNull();
  expect(reorderTerms(list, 'b', 'down')).toBeNull();
  expect(reorderTerms(list, 'missing', 'up')).toBeNull();
});

test('reorderTerms moves a category past other branches to its previous sibling', () => {
  // news, sport top level; world and local are children of news.
  const list = [term('news'), term('world', 'news'), term('sport'), term('local', 'news')];
  expect(reorderTerms(list, 'sport', 'up')).toEqual(['sport', 'world', 'news', 'local']);
  expect(reorderTerms(list, 'local', 'up')).toEqual(['news', 'local', 'sport', 'world']);
  expect(reorderTerms(list, 'world', 'up')).toBeNull();
  const after = reorderTerms(list, 'sport', 'up') ?? [];
  const byId = new Map(list.map((t) => [t.id, t]));
  const rows = termTree(after.flatMap((id) => byId.get(id) ?? []));
  expect(rows.map((r) => r.term.id)).toEqual(['sport', 'news', 'world', 'local']);
});

test('termSeo sets and clears noindex and keeps other robots directives', () => {
  const on = termSeo({ robots: 'nofollow' }, { title: ' Cat title ', description: 'Cat description', noindex: true });
  expect(on).toEqual({ title: 'Cat title', description: 'Cat description', robots: 'noindex, nofollow' });
  expect(isNoindex(on)).toBe(true);
  const off = termSeo(on, { title: '', description: 'Cat description', noindex: false });
  expect(off).toEqual({ title: '', description: 'Cat description', robots: 'nofollow' });
  expect(isNoindex(off)).toBe(false);
  expect(termSeo({ robots: 'NoIndex' }, { title: '', description: '', noindex: true }).robots).toBe('noindex');
});

test('termSeo and isNoindex treat non-string legacy values as empty', () => {
  const legacy = { title: 42, description: ['x'], robots: { noindex: true } };
  expect(isNoindex(legacy)).toBe(false);
  expect(termSeo(legacy, { title: 'T', description: '', noindex: true })).toEqual({
    title: 'T',
    description: '',
    robots: 'noindex',
  });
  expect(seoText(null)).toBe('');
  expect(seoText('kept')).toBe('kept');
});

test('mayRestoreFocus only takes focus from the page or the button that started the move', () => {
  expect(mayRestoreFocus({ onBody: true, dialogOpen: false }, 'a:up')).toBe(true);
  expect(mayRestoreFocus({ onBody: false, move: 'a:up', dialogOpen: false }, 'a:up')).toBe(true);
  // The editor tabbed to another control, or another row's Move button.
  expect(mayRestoreFocus({ onBody: false, dialogOpen: false }, 'a:up')).toBe(false);
  expect(mayRestoreFocus({ onBody: false, move: 'b:up', dialogOpen: false }, 'a:up')).toBe(false);
  // A dialog opened while the move ran.
  expect(mayRestoreFocus({ onBody: true, dialogOpen: true }, 'a:up')).toBe(false);
});

test('translateTargets offers the site languages less every selected term language', () => {
  // An editor cannot read GET /languages; the site's active languages are the source.
  expect(translateTargets(['en', 'de', 'fr'], ['en', 'en'])).toEqual(['de', 'fr']);
  // On All languages a mixed selection never offers a term's own language.
  expect(translateTargets(['en', 'de', 'fr'], ['en', 'de'])).toEqual(['fr']);
  expect(translateTargets([], ['en'])).toEqual([]);
});

test('presentIds drops selected ids whose rows were deleted or merged', () => {
  const rows = [term('a'), term('c')];
  expect(presentIds(['a', 'b', 'c'], rows)).toEqual(['a', 'c']);
  expect(presentIds(['b'], rows)).toEqual([]);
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

type TermRow = { id: string; taxonomy: 'category' | 'tag' };

// A fake API holding one entry's terms; it records every request. Its version
// is the term ids in order, and a PUT with another version gets 409.
function fakeEntryApi(terms: TermRow[]) {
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
      if (body.version !== version()) return conflict();
      stored = body.term_ids.map((id: string) => ({ id, taxonomy: id.startsWith('c') ? 'category' : 'tag' }));
    }
    return new Response(JSON.stringify({ data: stored, version: version() }), { status: 200 });
  };
  const version = () => stored.map((t) => t.id).join(',');
  // Another tab's write: the terms change without a call from this one.
  const elsewhere = (next: TermRow[]) => {
    stored = next;
  };
  return { calls, fetcher, stored: () => stored, elsewhere };
}

function conflict() {
  return new Response('{"title":"the entry\'s terms changed since they were read"}', {
    status: 409,
    headers: { 'content-type': 'application/problem+json' },
  });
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
  expect(api.calls[1]?.body).toEqual({ term_ids: ['c1', 't1', 't2'], version: 'c1,t1' });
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

test('a write refused with 409 reads the terms again and keeps the other tab\'s term', async () => {
  const api = fakeEntryApi([{ id: 't1', taxonomy: 'tag' }]);
  let first = true;
  const racing = async (url: string, init: RequestInit) => {
    const res = await api.fetcher(url, init);
    // Another tab adds t3 between this tab's first read and its PUT.
    if (first && (init.method ?? 'GET') === 'GET') {
      first = false;
      api.elsewhere([...api.stored(), { id: 't3', taxonomy: 'tag' }]);
    }
    return res;
  };
  const got = await addEntryTerm('e1', 't2', racing);
  expect(api.calls.map((c) => c.method)).toEqual(['GET', 'PUT', 'GET', 'PUT']);
  expect(got.map((t) => t.id)).toEqual(['t1', 't3', 't2']);
});

test('a second 409 gives up with the error', async () => {
  const calls: string[] = [];
  const fetcher = async (_url: string, init: RequestInit) => {
    const method = init.method ?? 'GET';
    calls.push(method);
    if (method === 'PUT') return conflict();
    return new Response(JSON.stringify({ data: [], version: 'v' }), { status: 200 });
  };
  await expect(addEntryTerm('e1', 't1', fetcher)).rejects.toMatchObject({ status: 409 });
  expect(calls).toEqual(['GET', 'PUT', 'GET', 'PUT']);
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

// A term write on a published entry can start a working draft, so the editor
// must refetch the entry to enable Publish changes and show the draft.
test('entryTermsWritten stores the terms and refetches the entry', async () => {
  const client = new QueryClient();
  client.setQueryData(entryKeys.detail('e1'), { id: 'e1', has_draft: false });
  const next: Term[] = [{ ...term('t1'), taxonomy: 'tag' }];
  await entryTermsWritten(client, 'e1', next);
  expect(client.getQueryData(entryTermsKey('e1'))).toEqual(next);
  expect(client.getQueryState(entryKeys.detail('e1'))?.isInvalidated).toBe(true);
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
