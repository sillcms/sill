/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { focusModeKey, readFocusMode, wordCount, writeFocusMode } from './focus-mode';

test('focus mode is remembered separately for each user', () => {
  const values = new Map<string, string>();
  const storage = {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => { values.set(key, value); },
    removeItem: (key: string) => { values.delete(key); },
  };
  writeFocusMode('writer-a', true, storage);
  expect(readFocusMode('writer-a', storage)).toBe(true);
  expect(readFocusMode('writer-b', storage)).toBe(false);
  writeFocusMode('writer-a', false, storage);
  expect(values.has(focusModeKey('writer-a'))).toBe(false);
});

test('word count includes title and rich body text but not structural values', () => {
  expect(wordCount(['A short title', [{ _type: 'block', children: [{ _type: 'span', text: 'Three more words' }] }]])).toBe(6);
});
