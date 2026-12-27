/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { bodyComparison, coverChanged, scalarComparisons } from './review-screen';

const base = {
  title: 'Live title',
  slug: 'live-title',
  comments_closed: false,
  excerpt: 'Live excerpt',
  seo: { title: 'Live search title', description: 'Same description' },
  body: [{ _type: 'block', children: [{ _type: 'span', text: 'Live words' }] }],
  cover_media_id: '00000000-0000-4000-8000-000000000001',
};

test('scalarComparisons marks only the fields that differ from live', () => {
  const rows = scalarComparisons({
    ...base,
    title: 'Draft title',
    seo: { title: 'Live search title', description: 'Same description' },
    live: base,
  });
  expect(rows.find((row) => row.id === 'title')?.changed).toBe(true);
  expect(rows.find((row) => row.id === 'title')?.parts).toEqual([
    { op: 'del', text: 'Live' },
    { op: 'add', text: 'Draft' },
    { op: 'same', text: ' title' },
  ]);
  for (const id of ['slug', 'excerpt', 'seo-title', 'seo-description']) {
    expect(rows.find((row) => row.id === id)?.changed).toBe(false);
  }
});

test('a new entry without live fields is shown unmarked', () => {
  const rows = scalarComparisons(base);
  expect(rows.every((row) => !row.changed)).toBe(true);
  expect(bodyComparison(base)).toEqual([{ op: 'same', text: 'Live words' }]);
});

test('coverChanged compares the live and draft cover ids', () => {
  expect(coverChanged({ ...base, live: base })).toBe(false);
  expect(coverChanged({ ...base, cover_media_id: '00000000-0000-4000-8000-000000000002', live: base })).toBe(true);
});
