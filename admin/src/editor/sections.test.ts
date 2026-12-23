/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { getSchema } from '@tiptap/core';
import { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { EditorState } from '@tiptap/pm/state';
import { fromEditor, type PMNode, type PTObject, SECTION_TYPES as CONVERTED, toEditor } from '../pt/convert';
import { ptExtensions } from '../pt/extensions';
import {
  anchorsIn,
  duplicateAt,
  guardedRemoval,
  insertSection,
  movedText,
  moveSection,
  newSection,
  removeSection,
  restoreSection,
  rowsForColumns,
  SECTION_TYPES,
  sectionHasContent,
  sectionsIn,
  sectionSummary,
  sectionType,
  setSectionKeySource,
  uniqueAnchor,
  updateSection,
} from './sections';

const schema = getSchema(ptExtensions());
const stateOf = (body: readonly PTObject[]) => EditorState.create({ schema, doc: ProseMirrorNode.fromJSON(schema, toEditor(body)) });
const bodyOf = (state: EditorState): PTObject[] => {
  const json: PMNode = JSON.parse(JSON.stringify(state.doc.toJSON()));
  return fromEditor(json);
};

let n = 0;
setSectionKeySource(() => `k${++n}`);

const section = (type: string, key: string, extra: Record<string, unknown> = {}): PTObject => {
  const t = sectionType(type);
  if (!t) throw new Error(type);
  return { _type: type, _key: key, ...t.starter(), ...extra };
};
const para = (text: string): PTObject => ({
  _type: 'block',
  _key: `p-${text}`,
  style: 'normal',
  markDefs: [],
  children: [{ _type: 'span', _key: `s-${text}`, text, marks: [] }],
});

test('the editor knows the eight section types the converter turns into section nodes', () => {
  expect(SECTION_TYPES.map((t) => t.type).sort()).toEqual([...CONVERTED].sort());
});

test('a body with sections comes back from the editor byte for byte, unknown fields included', () => {
  const body: PTObject[] = [
    para('intro'),
    { _type: 'sectionHero', heading: 'Hi', _key: 'h', schemaVersion: 2, settings: { hidden: true }, collapsed: true },
    {
      _type: 'sectionColumns',
      _key: 'c',
      columns: [{ blocks: [] }, { blocks: [para('in column two')] }, { blocks: [] }],
    },
  ];
  expect(JSON.stringify(bodyOf(stateOf(body)))).toBe(JSON.stringify(body));
});

test('the first section on a new page replaces its empty paragraph', () => {
  const empty = stateOf([]);
  const hero = sectionType('sectionHero');
  if (!hero) throw new Error('hero');
  const block = newSection(hero, anchorsIn(empty.doc));
  const after = empty.apply(insertSection(empty, block));
  expect(JSON.stringify(bodyOf(after))).toBe(JSON.stringify([block]));
  expect(block).toMatchObject({ heading: 'A clear headline', settings: { anchorId: 'hero' } });
});

test('a new section of a type already on the page gets the next free anchor id', () => {
  expect(uniqueAnchor('cta', new Set())).toBe('cta');
  expect(uniqueAnchor('cta', new Set(['cta']))).toBe('cta-2');
  expect(uniqueAnchor('cta-2', new Set(['cta', 'cta-2']))).toBe('cta-3');
});

const five = () =>
  stateOf([
    section('sectionHero', 'a'),
    para('between'),
    section('sectionCards', 'b'),
    section('sectionCta', 'c'),
    section('sectionFaq', 'd'),
    section('sectionQuote', 'e'),
  ]);
const order = (state: EditorState) => sectionsIn(state.doc).map((s) => s.block._key);

test('moving a section two places down jumps over other blocks and is announced as position 3 of 5', () => {
  const state = five();
  const once = moveSection(state, 0, 1);
  if (!once) throw new Error('no move');
  const s1 = state.apply(once);
  const twice = moveSection(s1, 1, 2);
  if (!twice) throw new Error('no move');
  const s2 = s1.apply(twice);
  expect(order(s2)).toEqual(['b', 'c', 'a', 'd', 'e']);
  expect(bodyOf(s2).map((b) => b._key)).toEqual(['p-between', 'b', 'c', 'a', 'd', 'e']);
  expect(movedText(2, 5)).toBe('moved to position 3 of 5');
  // Escape after a keyboard lift is covered in section-layer.test.tsx: the
  // lift never changes the document, so there is no move to reverse.
});

test('dragging the FAQ above the hero puts it first', () => {
  const state = five();
  const tr = moveSection(state, 3, 0);
  if (!tr) throw new Error('no move');
  expect(order(state.apply(tr))).toEqual(['d', 'a', 'b', 'c', 'e']);
});

test('a duplicate lands under the original with a new key and a different anchor id', () => {
  const state = stateOf([section('sectionCta', 'c', { settings: { anchorId: 'cta' } }), para('after')]);
  const tr = duplicateAt(state, 0);
  if (!tr) throw new Error('no duplicate');
  const body = bodyOf(state.apply(tr));
  expect(body.map((b) => b._type)).toEqual(['sectionCta', 'sectionCta', 'block']);
  expect(body[1]?._key).not.toBe('c');
  expect(body[1]?.settings).toEqual({ anchorId: 'cta-2' });
  expect(body[1]?.heading).toBe(body[0]?.heading);
});

test('a deleted section comes back at its place, and deleting the only block leaves an empty body', () => {
  const cards = section('sectionCards', 'b', { heading: 'Our work' });
  const state = stateOf([para('one'), cards, para('two')]);
  const pos = sectionsIn(state.doc)[0]?.pos ?? -1;
  const removed = state.apply(removeSection(state, pos));
  expect(bodyOf(removed).map((b) => b._key)).toEqual(['p-one', 'p-two']);
  const back = removed.apply(restoreSection(removed, cards, 1));
  expect(bodyOf(back)).toEqual(bodyOf(state));

  const only = stateOf([cards]);
  expect(bodyOf(only.apply(removeSection(only, 0)))).toEqual([]);
});

test('settings and collapse are stored on the section', () => {
  const state = stateOf([section('sectionHero', 'h')]);
  const next = state.apply(updateSection(state, 0, { ...section('sectionHero', 'h'), collapsed: true, settings: { hidden: true } }));
  expect(bodyOf(next)[0]).toMatchObject({ collapsed: true, settings: { hidden: true } });
});

test('a section counts as holding content once someone wrote in it', () => {
  for (const t of SECTION_TYPES) expect(sectionHasContent({ _type: t.type, _key: 'x', ...t.starter(), settings: { anchorId: 'a' } })).toBe(false);
  expect(sectionHasContent(section('sectionCards', 'b', { heading: 'Our work' }))).toBe(true);
  expect(sectionHasContent({ _type: 'sectionColumns', columns: [{ blocks: [] }, { blocks: [para('x')] }] })).toBe(true);
  expect(sectionHasContent({ _type: 'sectionHero', heading: '' })).toBe(false);
  expect(sectionHasContent({ _type: 'sectionInstall', heading: '', intro: '', commands: [{ label: '', command: 'make' }] })).toBe(true);
  expect(sectionHasContent({ _type: 'sectionLogos', label: 'Trusted by', logos: [] })).toBe(true);
});

test('a collapsed section sums itself up in one line', () => {
  expect(sectionSummary(section('sectionCta', 'c'))).toBe('Call to action: Ready to start?');
  expect(sectionSummary({ _type: 'sectionLogos', logos: [] })).toBe('Logos');
  expect(sectionSummary({ _type: 'sectionInstall', commands: [{ command: 'docker compose up' }] })).toBe('Install command: docker compose up');
});

test('editing a section without a _key is not taken for deleting it, and deleting it still is', () => {
  const keyless: PTObject = { _type: 'sectionCta', heading: 'Talk to us', text: 'We reply fast.', button: { text: 'Write', href: '/c' }, settings: { anchorId: 'talk' } };
  const state = stateOf([keyless, para('after')]);
  const at = sectionsIn(state.doc)[0];
  if (!at) throw new Error('no section');
  const edits = [
    { ...at.block, heading: 'Talk to us today' },
    { ...at.block, settings: { anchorId: 'contact' } },
    { ...at.block, collapsed: true },
  ];
  for (const next of edits) expect(guardedRemoval(updateSection(state, at.pos, next))).toBe(null);
  expect(guardedRemoval(state.tr.delete(at.pos, at.pos + at.node.nodeSize))).toBe(at.pos);
  // A different section put in its place is not an edit of it.
  const other = { _type: 'sectionQuote', quote: 'Fine work', name: '', role: '' };
  expect(guardedRemoval(updateSection(state, at.pos, other))).toBe(at.pos);
});

const keylessCta = (heading: string): PTObject => ({ _type: 'sectionCta', heading, text: 'We reply fast.', button: { text: 'Write', href: '/c' }, settings: { anchorId: heading } });

test('every section is keyed when a document loads, text blocks and spans stay as they are', () => {
  const state = stateOf([keylessCta('One'), para('x'), keylessCta('Two')]);
  const keys = sectionsIn(state.doc).map((s) => s.block._key);
  expect(keys.every((k) => typeof k === 'string' && k !== '')).toBe(true);
  expect(new Set(keys).size).toBe(2);
  expect(bodyOf(state)[1]).toEqual(para('x'));
});

test('replacing a populated keyless section with another of the same type still asks to confirm', () => {
  const state = stateOf([keylessCta('One'), keylessCta('Two')]);
  const [first, second] = sectionsIn(state.doc);
  if (!first || !second) throw new Error('no sections');
  // A ReplaceStep outside the edit path: the second section's node over the first.
  const tr = state.tr.replaceWith(first.pos, first.pos + first.node.nodeSize, second.node);
  expect(guardedRemoval(tr)).toBe(first.pos);
});

test('editing a section loaded without a key keeps the key it was given on load, and is not a deletion', () => {
  const state = stateOf([keylessCta('One')]);
  const at = sectionsIn(state.doc)[0];
  if (!at) throw new Error('no section');
  const key = at.block._key;
  expect(typeof key).toBe('string');
  const edit = updateSection(state, at.pos, { ...at.block, heading: 'One, edited' });
  expect(guardedRemoval(edit)).toBe(null);
  expect(sectionsIn(edit.doc)[0]?.block._key).toBe(key);
});

test('a section with no string key is never taken for one that survives', () => {
  let state = stateOf([keylessCta('One'), keylessCta('Two')]);
  for (const { pos, block } of sectionsIn(state.doc)) {
    const { _key, ...unkeyed } = block;
    state = state.apply(updateSection(state, pos, unkeyed));
  }
  const [first] = sectionsIn(state.doc);
  if (!first) throw new Error('no section');
  expect(guardedRemoval(state.tr.delete(first.pos, first.pos + first.node.nodeSize))).toBe(first.pos);
});

test('sections made after load carry a string key: added, duplicated and restored', () => {
  const type = sectionType('sectionCta');
  if (!type) throw new Error('no type');
  const added: PTObject = { _type: type.type, ...newSection(type, new Set()) };
  expect(typeof added._key).toBe('string');
  const state = stateOf([added, para('x')]);
  const dup = duplicateAt(state, 0);
  if (!dup) throw new Error('no duplicate');
  const keys = sectionsIn(dup.doc).map((s) => s.block._key);
  expect(keys.every((k) => typeof k === 'string')).toBe(true);
  expect(new Set(keys).size).toBe(2);
  const restored = restoreSection(state, added, 1);
  expect(sectionsIn(restored.doc).every((s) => typeof s.block._key === 'string')).toBe(true);
});

test('moving, removing, adding or renaming a comparison column moves its cells in every row', () => {
  const a = { heading: 'A' };
  const b = { heading: 'B' };
  const c = { heading: 'C' };
  const rows = [{ label: 'R', cells: [{ value: 'yes' }, { value: 'no' }, { value: 'text', text: 'c' }] }];
  const cells = (next: Record<string, unknown>[]) => rowsForColumns([a, b, c], next, rows)[0]?.cells;
  expect(cells([b, a, c])).toEqual([{ value: 'no' }, { value: 'yes' }, { value: 'text', text: 'c' }]);
  expect(cells([a, c])).toEqual([{ value: 'yes' }, { value: 'text', text: 'c' }]);
  expect(cells([a, b, c, { heading: 'D' }])).toEqual([{ value: 'yes' }, { value: 'no' }, { value: 'text', text: 'c' }, { value: 'no' }]);
  expect(cells([a, { heading: 'B2' }, c])).toEqual([{ value: 'yes' }, { value: 'no' }, { value: 'text', text: 'c' }]);
});

test('a new comparison section passes the API limits: a heading, 2 columns, one highlighted, one cell per column', () => {
  const t = sectionType('sectionComparison');
  if (!t) throw new Error('no comparison type');
  expect(t.label).toBe('Comparison table');
  const s = t.starter();
  const columns = Array.isArray(s.columns) ? s.columns : [];
  const rows = Array.isArray(s.rows) ? s.rows : [];
  expect(columns).toHaveLength(2);
  for (const row of rows) expect(row.cells).toHaveLength(columns.length);
  expect(sectionSummary({ _type: 'sectionComparison', ...s })).toBe('Comparison table: How we compare');
});
