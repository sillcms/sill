/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { canAddToRelease } from './editor/view';
import { NameSchema } from './release-ui';
import { commentPinText, fetchReleases, inTab, mayChangeEntries, mayChooseVersion, mayManage, mayRemove, publishRelease, readiness, type Release, tabCount } from './releases';
import { holder, withoutPublishing } from './test-capabilities';

const ME = 'me';
const as = (role: string) => ({ ...holder(role), id: ME });

describe('mayRemove and mayManage', () => {
  const mine = { owner_id: ME, status: 'open' as const };
  const theirs = { owner_id: 'someone', status: 'open' as const };
  test('the owner and an editor may remove any entry; an author an entry they may still edit', () => {
    expect(mayRemove(as('contributor'), mine, 'published')).toBe(true);
    expect(mayRemove(as('editor'), theirs, 'published')).toBe(true);
    expect(mayRemove(as('author'), theirs, 'published')).toBe(true);
    expect(mayRemove(as('contributor'), theirs, 'draft')).toBe(true);
    expect(mayRemove(as('contributor'), theirs, 'published')).toBe(false);
  });
  test('owning the release does not let a contributor choose the version of a published entry', () => {
    expect(mayRemove(as('contributor'), mine, 'published')).toBe(true);
    expect(mayChooseVersion(as('contributor'), mine, 'published')).toBe(false);
    expect(mayChooseVersion(as('contributor'), mine, 'draft')).toBe(true);
    expect(mayChooseVersion(as('editor'), mine, 'published')).toBe(true);
  });
  test('a scheduled release is changed only by who may publish its entries', () => {
    const scheduled = { owner_id: ME, status: 'scheduled' as const };
    for (const who of [as('contributor'), { ...withoutPublishing('author'), id: ME }, { ...withoutPublishing('editor'), id: ME }]) {
      expect(mayChangeEntries(who, scheduled)).toBe(false);
      expect(mayRemove(who, scheduled, 'draft')).toBe(false);
      expect(mayChooseVersion(who, scheduled, 'draft')).toBe(false);
      expect(mayChangeEntries(who, mine)).toBe(true);
    }
    expect(mayChangeEntries(as('author'), scheduled)).toBe(true);
    expect(mayRemove(as('author'), scheduled, 'draft')).toBe(true);
    expect(mayChooseVersion(as('editor'), scheduled, 'published')).toBe(true);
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
    expect(all.filter((r) => inTab(r, 'joinable')).map((x) => x.status)).toEqual(['open', 'scheduled']);
  });
});

test('commentPinText compares the pin with the live entry, then names a differing draft', () => {
  expect(commentPinText({ pinClosed: false, liveClosed: false, draftClosed: true, draftDiffers: true, liveEntry: true })).toBe(
    'This release keeps comments open on the live entry. The latest draft has comments closed.',
  );
  expect(commentPinText({ pinClosed: true, liveClosed: false, draftClosed: true, draftDiffers: false, liveEntry: true })).toBe('This release closes comments on the live entry.');
  expect(commentPinText({ pinClosed: false, liveClosed: true, draftClosed: true, draftDiffers: true, liveEntry: true })).toBe(
    'This release reopens comments on the live entry. The latest draft has comments closed.',
  );
  expect(commentPinText({ pinClosed: true, liveClosed: true, draftClosed: false, draftDiffers: true, liveEntry: true })).toBe(
    'This release keeps comments closed on the live entry. The latest draft has comments open.',
  );
  expect(commentPinText({ pinClosed: true, liveClosed: false, draftClosed: true, draftDiffers: false, liveEntry: false })).toBe(
    'Comments will be closed when the entry publishes.',
  );
  expect(commentPinText({ pinClosed: false, liveClosed: false, draftClosed: false, draftDiffers: false, liveEntry: false })).toBe(
    'Comments will be open when the entry publishes.',
  );
});

describe('fetchReleases', () => {
  const release = (n: number, status: Release['status']): Release => ({
    id: `r${n}`,
    name: `R${n}`,
    status,
    entry_count: 0,
    ready_count: 0,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
  });
  // 100 newer published releases, then the one open release.
  const all = [...Array.from({ length: 100 }, (_, i) => release(i, 'published')), release(100, 'open')];
  const counts = { open: 1, scheduled: 0, publishing: 0, published: 100, failed: 0 };
  // Answers as the API does: filter, then page.
  const server = (queries: string[]) => async (query: string) => {
    queries.push(query);
    const params = new URLSearchParams(query);
    const only = params.get('status')?.split(',');
    const offset = Number(params.get('offset'));
    return { data: all.filter((r) => !only || only.includes(r.status)).slice(offset, offset + Number(params.get('limit'))), counts };
  };
  test('an open release behind 100 newer ones comes in one filtered request', async () => {
    const queries: string[] = [];
    const open = await fetchReleases('open', server(queries));
    expect(open.data.map((r) => r.id)).toEqual(['r100']);
    expect(queries).toEqual(['limit=100&offset=0&status=open']);
    expect((await fetchReleases('joinable', server([]))).data.map((r) => r.id)).toEqual(['r100']);
  });
  test('Scheduled asks for publishing releases too, and All sends no filter', async () => {
    const queries: string[] = [];
    await fetchReleases('scheduled', server(queries));
    expect(queries).toEqual(['limit=100&offset=0&status=scheduled,publishing']);
    expect((await fetchReleases('all', server([]))).data).toHaveLength(101);
  });
  test('stops once the tab holds every release counts names', async () => {
    const queries: string[] = [];
    expect((await fetchReleases('published', server(queries))).data).toHaveLength(100);
    expect(queries).toHaveLength(1);
  });
});

test('a release name counts emoji as one character each, as the API does', () => {
  expect(NameSchema.safeParse({ name: '🎉'.repeat(200) }).success).toBe(true);
  expect(NameSchema.safeParse({ name: '🎉'.repeat(201) }).success).toBe(false);
  expect(NameSchema.safeParse({ name: '   ' }).success).toBe(false);
});

test('readiness reads as the list shows it', () => {
  expect(readiness({ status: 'open', entry_count: 0, ready_count: 0 })).toBe('No entries yet');
  expect(readiness({ status: 'open', entry_count: 5, ready_count: 4 })).toBe('4 of 5 ready');
  expect(readiness({ status: 'scheduled', entry_count: 3, ready_count: 3 })).toBe('All 3 ready');
  expect(readiness({ status: 'published', entry_count: 3, ready_count: 2 })).toBe('3 entries');
});

describe('publishRelease', () => {
  const realFetch = globalThis.fetch;
  afterEach(() => {
    globalThis.fetch = realFetch;
  });

  test('sends the version the user looked at', async () => {
    let sent: unknown;
    globalThis.fetch = Object.assign(
      async (_: RequestInfo | URL, init?: RequestInit) => {
        sent = JSON.parse(String(init?.body));
        return new Response(JSON.stringify({ data: {} }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      },
      { preconnect: realFetch.preconnect },
    );
    await publishRelease('r1', true, '2026-12-23T10:00:00Z');
    expect(sent).toEqual({ skip_failed: true, expected_updated_at: '2026-12-23T10:00:00Z' });
  });
});
