import { describe, expect, test } from 'bun:test';
import { type SeoCheckInput, seoProblems, seoSummary } from './seo-checks';

const filled: SeoCheckInput = {
  seoTitle: 'Winter menu is here: braises and soups',
  description: 'Slow braises, root vegetables and bread baked twice a day.',
  excerpt: 'The winter menu starts Monday.',
  ogImage: '',
  robots: '',
  body: [{ _type: 'image', _key: 'i1', alt: 'A pot of braised beef' }],
  hasCover: true,
  cover: { alt: 'A braise pot' },
  siteShareImage: false,
};

const messages = (input: Partial<SeoCheckInput>) => seoProblems({ ...filled, ...input }).map((p) => p.message);

describe('seoProblems', () => {
  test('an entry with every field filled has nothing to fix', () => {
    expect(seoProblems(filled)).toEqual([]);
    expect(seoSummary(0)).toBe('Nothing to fix');
  });

  test('empty search title and description are both listed', () => {
    const problems = seoProblems({ ...filled, seoTitle: '', description: '' });
    expect(problems.map((p) => p.message)).toEqual(['Search title is empty', 'Description is empty']);
    expect(problems.map((p) => p.field)).toEqual(['seo-title-input', 'seo-description']);
    expect(seoSummary(problems.length)).toBe('2 things to fix before this ranks well.');
  });

  test('a search title over 60 characters is listed with its length, and 60 is fine', () => {
    expect(messages({ seoTitle: 'x'.repeat(72) })).toEqual(['Search title is 72 of 60 characters']);
    expect(messages({ seoTitle: 'x'.repeat(60) })).toEqual([]);
    expect(messages({ seoTitle: 'x'.repeat(58) })).toEqual([]);
  });

  test('a description over 160 characters is listed with its length', () => {
    expect(messages({ description: 'x'.repeat(161) })).toEqual(['Description is 161 of 160 characters']);
    expect(messages({ description: 'x'.repeat(160) })).toEqual([]);
  });

  test('a blank excerpt is listed', () => {
    expect(messages({ excerpt: '  ' })).toEqual(['No excerpt']);
  });

  test('no share image is listed only when the entry, its cover and the site default all have none', () => {
    expect(messages({ hasCover: false, cover: null })).toEqual(['No share image']);
    expect(messages({ hasCover: false, cover: null, ogImage: '/media/share.png' })).toEqual([]);
    expect(messages({ hasCover: false, cover: null, siteShareImage: true })).toEqual([]);
    expect(messages({ hasCover: false, cover: null, siteShareImage: undefined })).toEqual([]);
  });

  test('a cover image without alt text is listed', () => {
    expect(messages({ cover: { alt: ' ' } })).toEqual(['Cover image has no alt text']);
  });

  test('body images without alt text are counted, and decorative images are fine', () => {
    const body = [
      { _type: 'image', _key: 'a' },
      { _type: 'image', _key: 'b', alt: '' },
      { _type: 'image', _key: 'c', decorative: true },
      { _type: 'block', _key: 'd', children: [] },
    ];
    expect(messages({ body })).toEqual(['2 images in the text have no alt text']);
    expect(messages({ body: body.slice(1) })).toEqual(['1 image in the text has no alt text']);
  });

  test('noindex is listed', () => {
    expect(messages({ robots: 'noindex, follow' })).toEqual(['This entry is hidden from search engines']);
  });

  test('one problem reads in the singular', () => {
    expect(seoSummary(1)).toBe('1 thing to fix before this ranks well.');
  });
});
