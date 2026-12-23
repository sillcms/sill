import { expect, test } from 'bun:test';
import { readView, writeView } from './editor-view';

function memory() {
  const items = new Map<string, string>();
  return { getItem: (k: string) => items.get(k) ?? null, setItem: (k: string, v: string) => void items.set(k, v) };
}

test('the view is remembered per user and starts as the form', () => {
  const storage = memory();
  expect(readView('u1', storage)).toBe('form');
  writeView('u1', 'visual', storage);
  expect(readView('u1', storage)).toBe('visual');
  expect(readView('u2', storage)).toBe('form');
  expect(readView(undefined, storage)).toBe('form');
});
