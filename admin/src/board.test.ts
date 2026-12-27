import { expect, test } from 'bun:test';
import { boardDraftFilters, boardPublishedFilters, boardReviewFilters, newestFirst, publishedWithinWeek } from './board';
import { type Entry, entryListParams } from './entries';

function entry(fields: Partial<Entry>): Entry {
  return {
    id: 'e1',
    type: 'post',
    slug: 'post',
    lang: 'en',
    translation_group: 'g1',
    status: 'draft',
    title: 'Post',
    body: [],
    seo: {},
    created_at: '2026-12-01T09:00:00Z',
    updated_at: '2026-12-01T09:00:00Z',
    version: 1,
    translation_status: 'in_progress',
    source_changed: false,
    comments_closed: false,
    excerpt: '',
    ...fields,
  };
}

test('every board column follows the selected content language', () => {
  for (const filters of [boardDraftFilters('ar'), boardReviewFilters('in_review', 'ar'), boardPublishedFilters('ar')]) {
    expect(entryListParams(filters).get('lang')).toBe('ar');
  }
});

test('board filters read draft, review and published entries through the entry list API', () => {
  expect(entryListParams(boardDraftFilters()).toString()).toBe('limit=100&offset=0&status=draft&sort=-updated_at&review_state=draft');
  expect(entryListParams(boardReviewFilters('changes_requested')).toString()).toBe(
    'limit=100&offset=0&sort=-updated_at&review_state=changes_requested',
  );
  expect(entryListParams(boardPublishedFilters()).toString()).toBe(
    'limit=100&offset=0&status=published&sort=-publish_date&review_state=draft',
  );
});

test('the Published column keeps the last seven days and drops older entries', () => {
  const now = new Date('2026-12-14T12:00:00Z');
  const yesterday = entry({ id: 'recent', status: 'published', published_at: '2026-12-13T12:00:00Z' });
  const edge = entry({ id: 'edge', status: 'published', published_at: '2026-12-07T12:00:00Z' });
  const old = entry({ id: 'old', status: 'published', published_at: '2026-12-06T12:00:00Z' });
  const missing = entry({ id: 'missing', status: 'published' });

  expect(publishedWithinWeek([old, yesterday, edge, missing], now).map((e) => e.id)).toEqual(['recent', 'edge']);
});

test('review states fetched separately merge newest first', () => {
  const older = entry({ id: 'older', updated_at: '2026-12-10T10:00:00Z' });
  const newer = entry({ id: 'newer', updated_at: '2026-12-12T10:00:00Z' });

  const input = [older, newer];
  expect(newestFirst(input).map((e) => e.id)).toEqual(['newer', 'older']);
  expect(input.map((e) => e.id)).toEqual(['older', 'newer']);
});
