/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { ApiError, type Fetcher } from './api';
import {
  type AdminTerm,
  bulkDeleteTerms,
  bulkTranslateTerms,
  fetchEveryTerm,
  isNoindex,
  mayRestoreFocus,
  moveTerms,
  presentIds,
  reorderTerms,
  seoText,
  termSeo,
  termTree,
  translateTargets,
  withTags,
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
