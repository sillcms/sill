import { describe, expect, test } from 'bun:test';
import { charCount, countMissingAlt, typeIsNoindex, type SeoCheckInput, seoProblems, seoSummary } from './seo-checks';

const filled: SeoCheckInput = {
  seoTitle: 'Winter menu is here: braises and soups',
  description: 'Slow braises, root vegetables and bread baked twice a day.',
  excerpt: 'The winter menu starts Monday.',
  ogImage: '',
  robots: '',
  bodyMissingAlt: 0,
  hasCover: true,
  cover: { alt: 'A braise pot' },
  siteShareImage: false,
  typeNoindex: false,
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
  });

  test('an unknown site default is reported as not confirmed, not as passing', () => {
    expect(messages({ hasCover: false, cover: null, siteShareImage: undefined })).toEqual(['Share image not confirmed']);
    expect(messages({ hasCover: true, siteShareImage: undefined })).toEqual([]);
  });

  test('a picked cover with blank alt text is listed at once', () => {
    expect(messages({ cover: { alt: '' } })).toEqual(['Cover image has no alt text']);
  });

  test('titles and descriptions count code points, so emoji sit on the 60 and 160 boundaries', () => {
    expect(charCount('a😀')).toBe(2);
    expect(messages({ seoTitle: `${'x'.repeat(59)}😀` })).toEqual([]);
    expect(messages({ seoTitle: `${'x'.repeat(60)}😀` })).toEqual(['Search title is 61 of 60 characters']);
    expect(messages({ description: `${'x'.repeat(159)}😀` })).toEqual([]);
    expect(messages({ description: `${'x'.repeat(160)}😀` })).toEqual(['Description is 161 of 160 characters']);
  });

  test('whitespace-only title and description count as empty', () => {
    expect(messages({ seoTitle: ' ', description: '\n ' })).toEqual(['Search title is empty', 'Description is empty']);
  });

  test('noindex inherited from the content type is listed when the entry has no robots text', () => {
    const inherited = seoProblems({ ...filled, robots: ' ', typeNoindex: true });
    expect(inherited.map((p) => p.message)).toEqual(['This entry is hidden from search engines']);
    expect(inherited[0]?.hint).toContain('content type');
    expect(messages({ robots: 'index', typeNoindex: true })).toEqual([]);
    expect(messages({ robots: '', typeNoindex: undefined })).toEqual(['Search visibility not confirmed']);
    expect(messages({ robots: 'index', typeNoindex: undefined })).toEqual([]);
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
    expect(countMissingAlt(body)).toBe(2);
    expect(messages({ bodyMissingAlt: 2 })).toEqual(['2 images in the text have no alt text']);
    expect(countMissingAlt(body.slice(1))).toBe(1);
    expect(messages({ bodyMissingAlt: 1 })).toEqual(['1 image in the text has no alt text']);
  });

  test('noindex is listed', () => {
    expect(messages({ robots: 'noindex, follow' })).toEqual(['This entry is hidden from search engines']);
  });

  test('a content type is noindex when its template says so', () => {
    expect(typeIsNoindex({ post: { noindex: true }, page: { noindex: false } }, 'post')).toBe(true);
    expect(typeIsNoindex({ post: { noindex: true }, page: { noindex: false } }, 'page')).toBe(false);
    expect(typeIsNoindex({}, 'event')).toBe(false);
  });

  test('a problem button wraps and grows instead of keeping the plain button height', async () => {
    const css = await Bun.file(new URL('./editor.css', import.meta.url)).text();
    const at = css.indexOf('.ed-seo-check {');
    expect(at).toBeGreaterThanOrEqual(0);
    const rule = css.slice(at, css.indexOf('}', at));
    expect(rule).toContain('height: auto;');
    expect(rule).toContain('white-space: normal;');
  });

  test('one problem reads in the singular', () => {
    expect(seoSummary(1)).toBe('1 thing to fix before this ranks well.');
  });
});
