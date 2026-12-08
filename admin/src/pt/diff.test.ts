/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { bodyLines, diffLines } from './diff';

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
