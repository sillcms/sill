/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { type AdminTerm, termTree } from './terms';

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
