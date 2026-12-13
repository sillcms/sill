/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { getSchema } from '@tiptap/core';
import { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { type PTObject, toEditor } from '../pt/convert';
import { ptExtensions } from '../pt/extensions';
import { anchorRange, blockText, NO_KEY, NO_SELECTION, selectionAnchor, TWO_BLOCKS } from './comments';

const schema = getSchema(ptExtensions());

const doc = (body: readonly PTObject[]) => ProseMirrorNode.fromJSON(schema, toEditor(body));

const para = (key: string | undefined, ...texts: string[]): PTObject => ({
  _type: 'block',
  ...(key !== undefined && { _key: key }),
  style: 'normal',
  markDefs: [],
  children: texts.map((text, i) => ({ _type: 'span', _key: `${key}s${i}`, text, marks: i === 1 ? ['strong'] : [] })),
});

// Position of a text offset inside the nth top-level block.
function at(d: ProseMirrorNode, index: number, offset: number): number {
  let pos = 0;
  for (let i = 0; i < index; i++) pos += d.child(i).nodeSize;
  return pos + 1 + offset;
}

test('blockText joins spans and writes a hard break as a newline, as the API reads the block', () => {
  const d = doc([para('a', 'one ', 'two', '\nthree')]);
  expect(blockText(d.child(0))).toBe('one two\nthree');
});

test('selectionAnchor quotes the selected text with offsets into the joined spans', () => {
  const d = doc([para('a', 'Intro.'), para('b', 'The first ', 'paragraph', ' here\nnext line')]);
  const result = selectionAnchor(d, at(d, 1, 4), at(d, 1, 19));
  expect(result).toEqual({ ok: true, anchor: { index: 1, key: 'b', quote: 'first paragraph', start: 4, end: 19 } });
  const afterBreak = selectionAnchor(d, at(d, 1, 25), at(d, 1, 29));
  expect(afterBreak).toEqual({ ok: true, anchor: { index: 1, key: 'b', quote: 'next', start: 25, end: 29 } });
});

test('selectionAnchor refuses an empty selection and one across two blocks', () => {
  const d = doc([para('a', 'First block'), para('b', 'Second block')]);
  expect(selectionAnchor(d, at(d, 0, 2), at(d, 0, 2))).toEqual({ ok: false, reason: NO_SELECTION });
  expect(selectionAnchor(d, at(d, 0, 2), at(d, 1, 3))).toEqual({ ok: false, reason: TWO_BLOCKS });
});

test('selectionAnchor refuses a loaded block without a _key, which never gets one', () => {
  const d = doc([para(undefined, 'No key here')]);
  expect(selectionAnchor(d, at(d, 0, 0), at(d, 0, 2))).toEqual({ ok: false, reason: NO_KEY });
});

test('anchorRange finds the quote at its offsets, moved within the block, or not at all', () => {
  const d = doc([para('a', 'Intro.'), para('b', 'Tighten this first paragraph')]);
  const anchor = { block_id: 'b', quote: 'first paragraph', start: 13, end: 28 };
  expect(anchorRange(d, anchor)).toEqual({ from: at(d, 1, 13), to: at(d, 1, 28) });

  const moved = doc([para('a', 'Intro.'), para('b', 'Now the first paragraph moved')]);
  expect(anchorRange(moved, anchor)).toEqual({ from: at(moved, 1, 8), to: at(moved, 1, 23) });

  const changed = doc([para('a', 'Intro.'), para('b', 'Tighten this opening paragraph')]);
  expect(anchorRange(changed, anchor)).toBeNull();
  expect(anchorRange(doc([para('a', 'Intro.')]), anchor)).toBeNull();
});
