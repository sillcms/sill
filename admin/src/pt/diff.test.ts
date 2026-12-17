/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { bodyLines, diffBodies, diffLines, diffWords } from './diff';

test('bodyLines renders text, styles, lists, images and unknown blocks', () => {
  expect(
    bodyLines([
      { _type: 'block', style: 'h2', children: [{ _type: 'span', text: 'Title' }] },
      { _type: 'block', children: [{ _type: 'span', text: 'Hello ' }, { _type: 'span', text: 'world' }] },
      { _type: 'block', listItem: 'bullet', children: [{ _type: 'span', text: 'item' }] },
      { _type: 'image', src: '/media/a.png', alt: 'A' },
      { _type: 'code', code: 'x' },
    ]),
  ).toEqual(['[h2] Title', 'Hello world', '• item', '[image: A /media/a.png]', '{"_type":"code","code":"x"}']);
});

test('diffLines marks removed, added and kept lines in order', () => {
  expect(diffLines(['a', 'b', 'c'], ['a', 'c', 'd'])).toEqual([
    { op: 'same', text: 'a' },
    { op: 'del', text: 'b' },
    { op: 'same', text: 'c' },
    { op: 'add', text: 'd' },
  ]);
  expect(diffLines([], ['x'])).toEqual([{ op: 'add', text: 'x' }]);
  expect(diffLines(['x'], [])).toEqual([{ op: 'del', text: 'x' }]);
});

test('diffWords marks changed words inline and keeps whitespace', () => {
  expect(diffWords('The opening paragraph welcomes readers.', 'The opening paragraph invites readers.')).toEqual([
    { op: 'same', text: 'The opening paragraph ' },
    { op: 'del', text: 'welcomes' },
    { op: 'add', text: 'invites' },
    { op: 'same', text: ' readers.' },
  ]);
});

test('diffWords keeps unchanged punctuation with the words around it', () => {
  expect(diffWords('The opening paragraph welcomes readers.', 'The opening paragraph invites readers again.')).toEqual([
    { op: 'same', text: 'The opening paragraph ' },
    { op: 'del', text: 'welcomes' },
    { op: 'add', text: 'invites' },
    { op: 'same', text: ' readers' },
    { op: 'add', text: ' again' },
    { op: 'same', text: '.' },
  ]);
});

test('diffBodies pairs a changed paragraph and keeps unchanged blocks unmarked', () => {
  const before = [
    { _type: 'block', children: [{ _type: 'span', text: 'Same words' }] },
    { _type: 'block', children: [{ _type: 'span', text: 'The old intro closes here' }] },
  ];
  const after = [
    { _type: 'block', children: [{ _type: 'span', text: 'Same words' }] },
    { _type: 'block', children: [{ _type: 'span', text: 'The new intro closes here' }] },
  ];
  expect(diffBodies(before, after)).toEqual([
    { op: 'same', text: 'Same words' },
    {
      op: 'change',
      before: 'The old intro closes here',
      after: 'The new intro closes here',
      parts: [
        { op: 'same', text: 'The ' },
        { op: 'del', text: 'old' },
        { op: 'add', text: 'new' },
        { op: 'same', text: ' intro closes here' },
      ],
    },
  ]);
});

test('diffBodies marks a formatting-only change and one-sided additions and removals', () => {
  const paragraph = { _type: 'block', children: [{ _type: 'span', text: 'Words', marks: [] }] };
  const formatted = { _type: 'block', children: [{ _type: 'span', text: 'Words', marks: ['strong'] }] };
  expect(diffBodies([paragraph], [formatted])[0]?.op).toBe('change');
  expect(diffBodies([], [paragraph])).toEqual([{ op: 'add', text: 'Words' }]);
  expect(diffBodies([paragraph], [])).toEqual([{ op: 'del', text: 'Words' }]);
});

test('diffBodies replaces a very long paragraph as a whole block', () => {
  const beforeText = Array.from({ length: 1000 }, (_, i) => `word${i}`).join(' ');
  const afterText = beforeText.replace('word999', 'changed');
  const block = (text: string) => ({ _type: 'block', children: [{ _type: 'span', text }] });
  const before = [block(beforeText), block('Ending')];
  const after = [block('Inserted'), block(afterText), block('Ending')];

  const rows = diffBodies(before, after);

  expect(rows).toEqual([
    { op: 'add', text: 'Inserted' },
    {
      op: 'change',
      before: beforeText,
      after: afterText,
      parts: [
        { op: 'del', text: beforeText },
        { op: 'add', text: afterText },
      ],
    },
    { op: 'same', text: 'Ending' },
  ]);
});

test('diffBodies pairs a changed paragraph across an inserted one', () => {
  const before = [
    { _type: 'block', children: [{ _type: 'span', text: 'The old intro closes here' }] },
    { _type: 'block', children: [{ _type: 'span', text: 'Ending' }] },
  ];
  const after = [
    { _type: 'block', children: [{ _type: 'span', text: 'A new first paragraph' }] },
    { _type: 'block', children: [{ _type: 'span', text: 'The new intro closes here' }] },
    { _type: 'block', children: [{ _type: 'span', text: 'Ending' }] },
  ];
  expect(diffBodies(before, after)).toEqual([
    { op: 'add', text: 'A new first paragraph' },
    {
      op: 'change',
      before: 'The old intro closes here',
      after: 'The new intro closes here',
      parts: [
        { op: 'same', text: 'The ' },
        { op: 'del', text: 'old' },
        { op: 'add', text: 'new' },
        { op: 'same', text: ' intro closes here' },
      ],
    },
    { op: 'same', text: 'Ending' },
  ]);
});

test('diffWords compares a field with an empty one as a single change', () => {
  const long = Array.from({ length: 5000 }, (_, i) => `word${i}`).join(' ');
  expect(diffWords(long, '')).toEqual([{ op: 'del', text: long }]);
  expect(diffWords('', long)).toEqual([{ op: 'add', text: long }]);
});
