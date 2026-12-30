/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { followsTitle, slugify, withRandomEnding } from './slug';

test('slugify', () => {
  expect(slugify('Hello, World!')).toBe('hello-world');
  expect(slugify('  Café crème -- 2026 ')).toBe('cafe-creme-2026');
  expect(slugify('שלום')).toBe('');
  expect(slugify(`${'a'.repeat(199)} b`)).toBe('a'.repeat(199));
  expect(slugify('Über uns')).toMatch(/^[a-z0-9]+(-[a-z0-9]+)*$/);
});

test('an ending keeps the slug valid when a long one is cut', () => {
  for (const n of [188, 189, 190, 199]) {
    const slug = withRandomEnding(slugify(`${'a'.repeat(n)} ${'b'.repeat(20)}`));
    expect(slug).toMatch(/^[a-z0-9]+(-[a-z0-9]+)*$/);
    expect(slug.length).toBeLessThanOrEqual(200);
  }
});

test('only a slug nobody chose follows the title', () => {
  expect(followsTitle('summer-menu', 'Summer menu')).toBe(true);
  expect(followsTitle('summer-menu-a1b2c3', 'Summer menu')).toBe(true);
  expect(followsTitle('untitled-a1b2c3', 'Untitled')).toBe(true);
  expect(followsTitle('untitled-a1b2c3', 'תפריט קיץ')).toBe(true);
  expect(followsTitle('untitled-jsj8kv', 'Untitled')).toBe(true);

  expect(followsTitle('untitled-202612', 'Untitled')).toBe(false);
  expect(followsTitle('untitled-summer', 'Untitled')).toBe(false);
  expect(followsTitle('untitled-jsj8kv', 'Summer menu')).toBe(false);
  expect(followsTitle('summer-menu-autumn', 'Summer menu')).toBe(false);
  expect(followsTitle('menu-a1b2c3', 'Summer menu')).toBe(false);
});
