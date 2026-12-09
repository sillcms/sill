/// <reference types="bun" />
import { expect, test } from 'bun:test';
import {
  type FlatItem,
  flatten,
  type MenuItem,
  moveItem,
  PICKER_SIZE,
  parentOptions,
  removeItem,
  searchEntries,
  setParent,
  toTree,
} from './menus';

function item(id: string, children: MenuItem[] = []): MenuItem {
  return { id, label: id, kind: 'url', url: `/${id}`, new_tab: false, position: 0, children };
}

// a
//   a1
//     a1x
//   a2
// b
// c
const tree = [item('a', [item('a1', [item('a1x')]), item('a2')]), item('b'), item('c')];

const keys = (flat: FlatItem[]) => flat.map((f) => `${f.key}<${f.parent}`);
const at = (flat: FlatItem[], key: string) => flat.findIndex((f) => f.key === key);

test('flatten lists items depth first with their parents', () => {
  expect(keys(flatten(tree))).toEqual(['a<', 'a1<a', 'a1x<a1', 'a2<a', 'b<', 'c<']);
});

test('toTree rebuilds the nesting and numbers positions per parent', () => {
  const back = toTree(flatten(tree));
  expect(back.map((n) => [n.label, n.position])).toEqual([
    ['a', 0],
    ['b', 1],
    ['c', 2],
  ]);
  expect(back[0]?.children.map((n) => [n.label, n.position])).toEqual([
    ['a1', 0],
    ['a2', 1],
  ]);
  expect(back[0]?.children[0]?.children[0]?.url).toBe('/a1x');
  expect(back[0]?.id).toBeUndefined();
});

test('toTree sends only the target its kind uses', () => {
  const heading = flatten([item('h')]).map((f) => ({ ...f, kind: 'heading' as const, new_tab: true }));
  expect(toTree(heading)[0]).toEqual({ label: 'h', kind: 'heading', new_tab: false, position: 0, children: [] });
  const deleted: FlatItem[] = [{ key: 'd', parent: '', kind: 'entry', label: 'Gone', url: '', new_tab: false }];
  expect(toTree(deleted)[0]).toEqual({ label: 'Gone', kind: 'entry', new_tab: false, position: 0, children: [] });
});

test('moving up or down swaps whole subtrees among siblings', () => {
  const flat = flatten(tree);
  expect(keys(moveItem(flat, at(flat, 'b'), -1))).toEqual(['b<', 'a<', 'a1<a', 'a1x<a1', 'a2<a', 'c<']);
  expect(keys(moveItem(flat, at(flat, 'a'), 1))).toEqual(['b<', 'a<', 'a1<a', 'a1x<a1', 'a2<a', 'c<']);
  expect(keys(moveItem(flat, at(flat, 'a2'), -1))).toEqual(['a<', 'a2<a', 'a1<a', 'a1x<a1', 'b<', 'c<']);
  expect(keys(moveItem(flat, at(flat, 'a'), -1))).toEqual(keys(flat));
  expect(keys(moveItem(flat, at(flat, 'c'), 1))).toEqual(keys(flat));
});

test('parent options leave out the item, its descendants and parents too deep for its subtree', () => {
  const flat = flatten(tree);
  // a spans three levels, so it fits only at the top.
  expect(parentOptions(flat, at(flat, 'a'))).toEqual(['']);
  // a1 spans two levels: under a top-level item only.
  expect(parentOptions(flat, at(flat, 'a1'))).toEqual(['', 'a', 'b', 'c']);
  expect(parentOptions(flat, at(flat, 'b'))).toEqual(['', 'a', 'a1', 'a2', 'c']);
});

test('setParent moves the subtree to the end of the new parent', () => {
  const flat = flatten(tree);
  expect(keys(setParent(flat, at(flat, 'a1'), 'c'))).toEqual(['a<', 'a2<a', 'b<', 'c<', 'a1<c', 'a1x<a1']);
  expect(keys(setParent(flat, at(flat, 'a1'), ''))).toEqual(['a<', 'a2<a', 'b<', 'c<', 'a1<', 'a1x<a1']);
  expect(keys(setParent(flat, at(flat, 'c'), 'a'))).toEqual(['a<', 'a1<a', 'a1x<a1', 'a2<a', 'c<a', 'b<']);
  expect(keys(setParent(flat, at(flat, 'b'), 'a1x'))).toEqual(keys(flat));
  expect(keys(setParent(flat, at(flat, 'a'), 'a2'))).toEqual(keys(flat));
});

test('removing an item removes its subtree', () => {
  const flat = flatten(tree);
  expect(keys(removeItem(flat, at(flat, 'a1')))).toEqual(['a<', 'a2<a', 'b<', 'c<']);
});

test('searchEntries reads past pages of trashed entries', async () => {
  const entry = (i: number, status: string) => ({ id: `e${i}`, title: `E${i}`, status });
  const all = [
    ...Array.from({ length: 150 }, (_, i) => entry(i, 'trash')),
    ...Array.from({ length: 30 }, (_, i) => entry(150 + i, 'draft')),
  ];
  const fetcher = async (url: string) => {
    const q = new URL(url, 'http://x').searchParams;
    const offset = Number(q.get('offset'));
    return new Response(JSON.stringify({ data: all.slice(offset, offset + Number(q.get('limit'))) }), { status: 200 });
  };
  const got = await searchEntries('en', '', undefined, fetcher);
  expect(got.map((e) => e.id)).toEqual(Array.from({ length: PICKER_SIZE }, (_, i) => `e${150 + i}`));
});
