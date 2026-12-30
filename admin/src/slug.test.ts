/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { z } from 'zod';
import { canonicalSlug, encodeSlug, followsTitle, slugify, withRandomEnding } from './slug';

const Cases = z.object({
  canonical: z.array(
    z.discriminatedUnion('valid', [
      z.object({
        name: z.string(),
        input: z.string(),
        valid: z.literal(true),
        canonical: z.string(),
        encoded: z.string(),
        decomposed: z.boolean().optional(),
      }),
      z.object({ name: z.string(), input: z.string(), valid: z.literal(false), decomposed: z.boolean().optional() }),
    ]),
  ),
  titles: z.array(z.object({ name: z.string(), title: z.string(), slug: z.string() })),
  latin: z.array(z.object({ letter: z.string(), ascii: z.string() })),
  ignorable: z.array(z.object({ from: z.string(), to: z.string() })),
});
// The Go validator's tests read the same table, so the two sides cannot drift apart.
const cases = Cases.parse(JSON.parse(readFileSync(new URL('../../shared/slug-cases.json', import.meta.url), 'utf8')));

test('canonicalSlug matches the shared table', () => {
  for (const tc of cases.canonical) {
    const input = tc.decomposed ? 'café-über' : tc.input;
    const got = canonicalSlug(input);
    if (tc.valid) {
      expect(got, tc.name).toBe(tc.canonical);
      expect(encodeSlug(got ?? ''), `${tc.name} encoded`).toBe(tc.encoded);
    } else {
      expect(got, tc.name).toBeNull();
    }
  }
});

test('slugify matches the shared title table', () => {
  for (const tc of cases.titles) {
    expect(slugify(tc.title), tc.name).toBe(tc.slug);
  }
});

test('slugify spells the shared Latin letters', () => {
  for (const tc of cases.latin) {
    expect(slugify(tc.letter), tc.letter).toBe(tc.ascii);
  }
});

test('slugify cuts on UTF-8 byte boundaries', () => {
  expect(slugify(`${'a'.repeat(199)} b`)).toBe('a'.repeat(199));
  // 68 Japanese characters are 204 bytes: the cut leaves 66, at a boundary.
  expect(slugify('日'.repeat(68))).toBe('日'.repeat(66));
});

test('an ending keeps the slug valid when a long one is cut', () => {
  for (const n of [188, 189, 190, 199]) {
    const slug = withRandomEnding(slugify(`${'a'.repeat(n)} ${'b'.repeat(20)}`));
    expect(slug).toMatch(/^[a-z0-9]+(-[a-z0-9]+)*$/);
    expect(slug.length).toBeLessThanOrEqual(200);
  }
  // A 192-byte slug leaves room for the ending without breaking a character.
  const cut = withRandomEnding('日'.repeat(64));
  expect(canonicalSlug(cut)).toBe(cut);
  expect(new TextEncoder().encode(cut).length).toBeLessThanOrEqual(200);
});

test('only a slug nobody chose follows the title', () => {
  expect(followsTitle('summer-menu', 'Summer menu')).toBe(true);
  expect(followsTitle('summer-menu-a1b2c3', 'Summer menu')).toBe(true);
  expect(followsTitle('untitled-a1b2c3', 'Untitled')).toBe(true);
  expect(followsTitle('untitled-jsj8kv', 'Untitled')).toBe(true);

  expect(followsTitle('untitled-202612', 'Untitled')).toBe(false);
  expect(followsTitle('untitled-summer', 'Untitled')).toBe(false);
  expect(followsTitle('untitled-jsj8kv', 'Summer menu')).toBe(false);
  expect(followsTitle('summer-menu-autumn', 'Summer menu')).toBe(false);
  expect(followsTitle('menu-a1b2c3', 'Summer menu')).toBe(false);
});

test('canonicalSlug refuses the shared invisible characters', () => {
  const accepted: string[] = [];
  for (const { from, to } of cases.ignorable) {
    for (let code = parseInt(from, 16); code <= parseInt(to, 16); code++) {
      const rune = String.fromCodePoint(code);
      if ([rune, `a${rune}b`, `ab${rune}`].some((input) => canonicalSlug(input) !== null)) accepted.push(code.toString(16));
    }
  }
  expect(accepted).toEqual([]);
});
