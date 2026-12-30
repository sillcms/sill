/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import type { PTObject } from '../pt/convert';
import { type AnalysisInput, analyze, countKeyword, countWords, metrics, sentences } from './analysis';

const block = (text: string, style = 'normal', extra: Record<string, unknown> = {}): PTObject => ({
  _type: 'block',
  style,
  markDefs: [],
  children: [{ _type: 'span', text, marks: [] }],
  ...extra,
});
const linked = (text: string, href: string): PTObject => ({
  _type: 'block',
  style: 'normal',
  markDefs: [{ _type: 'link', _key: 'l1', href }],
  children: [{ _type: 'span', text, marks: ['l1'] }],
});
const image = (alt: string | undefined, decorative?: boolean): PTObject => ({
  _type: 'image',
  src: '/a.png',
  width: 1,
  height: 1,
  ...(alt === undefined ? {} : { alt }),
  ...(decorative === undefined ? {} : { decorative }),
});
const words = (n: number, word = 'word') => Array.from({ length: n }, () => word).join(' ');

const base: AnalysisInput = { title: '', slug: '', seoTitle: '', description: '', body: [], keyword: '' };
const check = (input: Partial<AnalysisInput>, id: string) => analyze({ ...base, ...input }).checks.find((c) => c.id === id);

describe('counting', () => {
  test('words skip punctuation-only tokens and count any script', () => {
    expect(countWords('  Hello, world — again!  ')).toBe(3);
    expect(countWords('שלום עולם 2026')).toBe(3);
    expect(countWords('')).toBe(0);
  });

  test('Chinese and Japanese characters count one word each', () => {
    expect(countWords('我喜欢咖啡。')).toBe(5);
    expect(countWords('コーヒーが好き and tea')).toBe(9);
  });

  test('sentences split after end punctuation', () => {
    expect(sentences('One two. Three? Four! Five')).toEqual(['One two.', 'Three?', 'Four!', 'Five']);
    expect(sentences('v1.2 is out')).toEqual(['v1.2 is out']);
    expect(sentences('我喜欢咖啡。你呢？')).toEqual(['我喜欢咖啡。', '你呢？']);
  });

  test('keyword matches whole words, ignoring case and spacing', () => {
    expect(countKeyword('Go CMS and go  cms; GOCMS is not one.', 'go cms')).toBe(2);
    expect(countKeyword('cats category', 'cat')).toBe(0);
    expect(countKeyword('price (USD) here', '(usd)')).toBe(1);
    expect(countKeyword('anything', '  ')).toBe(0);
    expect(countKeyword('我喜欢咖啡，咖啡很好', '咖啡')).toBe(2);
  });

  test('metrics count text blocks only and round reading time up', () => {
    expect(metrics([block(words(201)), image('alt text here'), { _type: 'code', code: 'x y z' }])).toEqual({
      words: 201,
      characters: 201 * 5 - 1,
      readingMinutes: 2,
    });
    expect(metrics([]).readingMinutes).toBe(0);
  });
});

describe('length checks', () => {
  test('SEO title falls back to the entry title', () => {
    expect(check({ title: 'Short' }, 'title-length')?.status).toBe('warn');
    expect(check({ title: 'Short', seoTitle: 'A search title of a good length here' }, 'title-length')?.status).toBe('good');
    expect(check({ title: 'x'.repeat(61) }, 'title-length')?.message).toContain('long');
  });

  test('description', () => {
    expect(check({}, 'description-length')?.message).toContain('default description');
    expect(check({ description: 'x'.repeat(100) }, 'description-length')?.status).toBe('good');
    expect(check({ description: 'x'.repeat(161) }, 'description-length')?.status).toBe('warn');
  });

  test('body length', () => {
    expect(check({}, 'body-length')?.status).toBe('bad');
    expect(check({ body: [block(words(299))] }, 'body-length')?.status).toBe('warn');
    expect(check({ body: [block(words(300))] }, 'body-length')?.status).toBe('good');
  });
});

describe('focus keyword', () => {
  test('no keyword, no keyword checks', () => {
    expect(analyze({ ...base, body: [block('text')] }).checks.some((c) => c.id.startsWith('keyword-'))).toBe(false);
  });

  test('found everywhere', () => {
    const body = [block('Coffee beans are roasted here.'), block('Roasting coffee beans', 'h2'), block(words(200))];
    const ids = analyze({
      ...base,
      keyword: 'Coffee Beans',
      seoTitle: 'Coffee beans guide',
      description: 'All about coffee beans.',
      slug: 'best-coffee-beans',
      body,
    }).checks.filter((c) => c.id.startsWith('keyword-'));
    expect(ids.map((c) => [c.id, c.status])).toEqual([
      ['keyword-title', 'good'],
      ['keyword-description', 'good'],
      ['keyword-slug', 'good'],
      ['keyword-intro', 'good'],
      ['keyword-heading', 'good'],
      ['keyword-density', 'good'],
    ]);
  });

  test('missing everywhere', () => {
    const input = { keyword: 'tea', title: 'Coffee', slug: 'teapot', body: [block('Intro', 'h2'), block('About coffee.')] };
    expect(check(input, 'keyword-title')?.status).toBe('bad');
    expect(check(input, 'keyword-description')?.status).toBe('warn');
    expect(check(input, 'keyword-slug')?.status).toBe('warn');
    expect(check(input, 'keyword-intro')?.status).toBe('warn');
    expect(check(input, 'keyword-heading')?.status).toBe('warn');
    expect(check(input, 'keyword-density')?.status).toBe('bad');
  });

  test('density too high', () => {
    expect(check({ keyword: 'tea', body: [block(`tea ${words(9)}`)] }, 'keyword-density')?.message).toContain('too often');
  });

  test('an accented keyword matches the kept and accent-free slug forms', () => {
    expect(check({ keyword: 'café', slug: 'café', body: [block('café')] }, 'keyword-slug')?.status).toBe('good');
    expect(check({ keyword: 'café', slug: 'cafe', body: [block('café')] }, 'keyword-slug')?.status).toBe('good');
  });

  test('a slug typed in capitals or decomposed is compared as it will be stored', () => {
    for (const slug of ['CAF\u00c9', 'cafe\u0301', 'CAFE\u0301']) {
      expect(check({ keyword: 'caf\u00e9', slug, body: [block('caf\u00e9')] }, 'keyword-slug')?.status).toBe('good');
    }
    expect(check({ keyword: 'tea', slug: 'CAF\u00c9', body: [block('tea')] }, 'keyword-slug')?.status).toBe('warn');
  });

  test('a keyword in another script joins the slug check', () => {
    expect(check({ keyword: 'קפה', slug: 'קפה-טוב', body: [block('קפה טוב')] }, 'keyword-slug')?.status).toBe('good');
    expect(check({ keyword: 'קפה', slug: 'other', body: [block('קפה טוב')] }, 'keyword-slug')?.status).toBe('warn');
  });

  test('a keyword with no letters at all skips the slug check', () => {
    expect(check({ keyword: '!!!', body: [block('!!!')] }, 'keyword-slug')).toBeUndefined();
  });
});

describe('structure', () => {
  test('headings', () => {
    expect(check({ body: [block('Top', 'h1'), block('text')] }, 'headings')?.message).toContain('Heading 1');
    expect(check({ body: [block('A', 'h2'), block('B', 'h4')] }, 'headings')?.message).toContain('H2 to H4');
    expect(check({ body: [block('B', 'h3')] }, 'headings')?.message).toContain('H1 to H3');
    expect(check({ body: [block('A', 'h2'), block('B', 'h3'), block('C', 'h2')] }, 'headings')?.status).toBe('good');
    expect(check({ body: [block(words(300))] }, 'headings')?.status).toBe('warn');
    expect(check({ body: [block(words(10))] }, 'headings')).toBeUndefined();
  });

  test('page section headings count as headings', () => {
    const hero = { _type: 'sectionHero', heading: 'Welcome' };
    expect(check({ body: [hero, block('A', 'h3')] }, 'headings')?.status).toBe('good');
    expect(check({ body: [hero, block('A', 'h4')] }, 'headings')?.message).toContain('H2 to H4');
    expect(check({ body: [hero, block(words(300))] }, 'headings')?.status).toBe('good');
  });

  test('image alt text', () => {
    expect(check({ body: [image('A cat')] }, 'images')?.status).toBe('good');
    expect(check({ body: [image('', true)] }, 'images')?.status).toBe('good');
    expect(check({ body: [image(''), image(undefined), image('ok')] }, 'images')?.message).toContain('2 of 3 images');
    expect(check({ body: [block('text')] }, 'images')).toBeUndefined();
  });

  test('links', () => {
    expect(check({ body: [block('text')] }, 'links')?.status).toBe('warn');
    expect(check({ body: [linked('out', 'https://example.com')] }, 'links')?.message).toContain('none to this site');
    expect(check({ body: [linked('in', '/about'), linked('out', 'https://example.com')] }, 'links')?.status).toBe('good');
    const unused = block('text', 'normal', { markDefs: [{ _type: 'link', _key: 'x', href: '/about' }] });
    expect(check({ body: [unused] }, 'links')?.status).toBe('warn');
  });
});

describe('readability', () => {
  test('long sentences', () => {
    const long = `${words(21)}.`;
    expect(check({ body: [block(`${long} Short one. Another short. And one more.`)] }, 'sentences')?.status).toBe('good');
    expect(check({ body: [block(`${long} ${long} Short one.`)] }, 'sentences')?.message).toContain('67%');
  });

  test('headings and list items are not prose', () => {
    expect(check({ body: [block(words(30), 'h2'), block(words(30), 'normal', { listItem: 'bullet' })] }, 'sentences')).toBeUndefined();
  });

  test('long paragraphs', () => {
    expect(check({ body: [block(words(151))] }, 'paragraphs')?.status).toBe('warn');
    expect(check({ body: [block(words(150))] }, 'paragraphs')).toBeUndefined();
  });
});
