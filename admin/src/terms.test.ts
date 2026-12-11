/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { type AdminTerm, fetchEveryTerm, termTree, withTags } from './terms';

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
