/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { slugify } from './slug';

test('slugify', () => {
  expect(slugify('Hello, World!')).toBe('hello-world');
  expect(slugify('  Café crème -- 2026 ')).toBe('cafe-creme-2026');
  expect(slugify('שלום')).toBe('');
  expect(slugify(`${'a'.repeat(199)} b`)).toBe('a'.repeat(199));
  expect(slugify('Über uns')).toMatch(/^[a-z0-9]+(-[a-z0-9]+)*$/);
});
