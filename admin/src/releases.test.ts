/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { canAddToRelease } from './editor/view';
import { inTab, joinable, mayManage, mayPublishAll, mayRemove, readiness, type Release, tabCount } from './releases';
import { holder, withoutPublishing } from './test-capabilities';

const ME = 'me';
const as = (role: string) => ({ ...holder(role), id: ME });

describe('mayPublishAll', () => {
  // The API hides other people's entries from a user without edit_any, so
  // only publish_any proves the user may publish every entry.
  test('only a user who may publish any entry sees Publish now and Schedule', () => {
    expect(mayPublishAll(as('editor'))).toBe(true);
    expect(mayPublishAll(as('author'))).toBe(false);
    expect(mayPublishAll(as('contributor'))).toBe(false);
    expect(mayPublishAll(withoutPublishing('editor'))).toBe(false);
  });
});

describe('mayRemove and mayManage', () => {
  const mine = { owner_id: ME };
  const theirs = { owner_id: 'someone' };
  test('the owner and an editor may remove any entry; an author an entry they may still edit', () => {
    expect(mayRemove(as('contributor'), mine, 'published')).toBe(true);
    expect(mayRemove(as('editor'), theirs, 'published')).toBe(true);
    expect(mayRemove(as('author'), theirs, 'published')).toBe(true);
    expect(mayRemove(as('contributor'), theirs, 'draft')).toBe(true);
    expect(mayRemove(as('contributor'), theirs, 'published')).toBe(false);
  });
  test('only the owner or an editor may rename or delete', () => {
    expect(mayManage(as('author'), mine)).toBe(true);
    expect(mayManage(as('author'), theirs)).toBe(false);
    expect(mayManage(as('editor'), theirs)).toBe(true);
  });
});

test('Add to release shows on the author’s own entry, not on someone else’s', () => {
  expect(canAddToRelease({ author_id: ME, status: 'draft' }, as('author'))).toBe(true);
  expect(canAddToRelease({ author_id: 'someone', status: 'draft' }, as('author'))).toBe(false);
  expect(canAddToRelease({ author_id: 'someone', status: 'published' }, as('editor'))).toBe(true);
  expect(canAddToRelease({ author_id: ME, status: 'published' }, as('contributor'))).toBe(false);
});

describe('list tabs', () => {
  const counts = { open: 2, scheduled: 1, publishing: 1, published: 4, failed: 1 };
  test('a publishing release sits under Scheduled, and All counts every status', () => {
    expect(inTab({ status: 'publishing' }, 'scheduled')).toBe(true);
    expect(inTab({ status: 'scheduled' }, 'open')).toBe(false);
    expect(inTab({ status: 'failed' }, 'all')).toBe(true);
    expect(tabCount(counts, 'scheduled')).toBe(2);
    expect(tabCount(counts, 'all')).toBe(9);
    expect(tabCount(undefined, 'open')).toBeUndefined();
  });
  test('only open and scheduled releases take new entries', () => {
    const all: Array<Pick<Release, 'status'>> = (['open', 'scheduled', 'publishing', 'published', 'failed'] as const).map((status) => ({ status }));
    expect(joinable(all).map((x) => x.status)).toEqual(['open', 'scheduled']);
  });
});

test('readiness reads as the list shows it', () => {
  expect(readiness({ status: 'open', entry_count: 0, ready_count: 0 })).toBe('No entries yet');
  expect(readiness({ status: 'open', entry_count: 5, ready_count: 4 })).toBe('4 of 5 ready');
  expect(readiness({ status: 'scheduled', entry_count: 3, ready_count: 3 })).toBe('All 3 ready');
  expect(readiness({ status: 'published', entry_count: 3, ready_count: 2 })).toBe('3 entries');
});
