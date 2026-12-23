import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { can, type HasEditOwn, mayEditOwn } from './capabilities';

export type Release = components['schemas']['Release'];
export type ReleaseEntry = components['schemas']['ReleaseEntry'];
export type ReleaseCounts = components['schemas']['ReleaseCounts'];
export type ReleaseStatus = Release['status'];
export type ReleaseComparison = components['schemas']['ReleaseComparison'];
export type ReleaseSkipped = components['schemas']['ReleaseSkippedEntry'];
type ReleaseList = { data: Release[]; counts: ReleaseCounts };

export const RELEASE_TABS = ['open', 'scheduled', 'failed', 'published', 'all'] as const;
export type ReleaseTab = (typeof RELEASE_TABS)[number];
// The releases an entry can join: open and scheduled ones.
type ReleaseFilter = ReleaseTab | 'joinable';

export const STATUS_WORDS: Record<ReleaseStatus, string> = {
  open: 'Open',
  scheduled: 'Scheduled',
  publishing: 'Publishing',
  published: 'Published',
  failed: 'Failed',
};

export const releaseKeys = {
  all: ['releases'] as const,
  lists: () => [...releaseKeys.all, 'list'] as const,
  list: (status: ReleaseFilter) => [...releaseKeys.lists(), { status }] as const,
  detail: (id: string) => [...releaseKeys.all, 'detail', id] as const,
  compare: (id: string, entryId: string) => [...releaseKeys.detail(id), 'compare', entryId] as const,
  forEntry: (entryId: string) => [...releaseKeys.all, 'entry', entryId] as const,
};

const PAGE = 100;

// The list endpoint has no status filter yet (#604), so this reads pages of
// the newest releases until it holds as many in the filter as counts says
// there are, or the pages run out.
export async function fetchReleases(status: ReleaseFilter, fetchPage: (offset: number) => Promise<ReleaseList>): Promise<ReleaseList> {
  const byId = new Map<string, Release>();
  for (let offset = 0; ; offset += PAGE) {
    const page = await fetchPage(offset);
    // A release created between two reads shifts the pages by one, so the
    // same release can come twice.
    for (const release of page.data) if (inTab(release, status)) byId.set(release.id, release);
    if (page.data.length < PAGE || byId.size >= (tabCount(page.counts, status) ?? 0)) {
      return { data: [...byId.values()], counts: page.counts };
    }
  }
}

export const releaseListQuery = (status: ReleaseFilter) =>
  queryOptions({
    queryKey: releaseKeys.list(status),
    queryFn: ({ signal }) => fetchReleases(status, (offset) => api<ReleaseList>(`/releases?limit=${PAGE}&offset=${offset}`, { signal })),
  });

export const releaseQuery = (id: string) =>
  queryOptions({
    queryKey: releaseKeys.detail(id),
    queryFn: async ({ signal }) => (await api<{ data: Release }>(`/releases/${id}`, { signal })).data,
  });

export const compareQuery = (id: string, entryId: string) =>
  queryOptions({
    queryKey: releaseKeys.compare(id, entryId),
    queryFn: async ({ signal }) =>
      (await api<{ data: ReleaseComparison }>(`/releases/${id}/entries/${entryId}/compare`, { signal })).data,
  });

// The open and scheduled releases holding one entry: at most one.
export const entryReleasesQuery = (entryId: string) =>
  queryOptions({
    queryKey: releaseKeys.forEntry(entryId),
    queryFn: async ({ signal }) => (await api<{ data: Release[] }>(`/entries/${entryId}/releases`, { signal })).data,
  });

const json = (method: string, body?: unknown): RequestInit => ({
  method,
  ...(body !== undefined && { body: JSON.stringify(body) }),
});

export const createRelease = async (name: string) => (await api<{ data: Release }>('/releases', json('POST', { name }))).data;
export const renameRelease = async (id: string, name: string) =>
  (await api<{ data: Release }>(`/releases/${id}`, json('PATCH', { name }))).data;
export const deleteRelease = (id: string) => api<void>(`/releases/${id}`, json('DELETE'));
// created is false when the entry was already in the release; its pin is then
// left as it was.
export const addToRelease = async (id: string, entryId: string) => {
  const res = await api<{ data: Release; created: boolean }>(`/releases/${id}/entries`, json('POST', { entry_id: entryId }));
  return { release: res.data, created: res.created };
};
export const removeFromRelease = (id: string, entryId: string) => api<void>(`/releases/${id}/entries/${entryId}`, json('DELETE'));
export const chooseVersion = async (id: string, entryId: string, use: 'latest' | 'pinned') =>
  (await api<{ data: Release }>(`/releases/${id}/entries/${entryId}`, json('PUT', { use }))).data;
// seen is the updated_at of the release the user is looking at: the API refuses
// one that changed since.
export const scheduleRelease = async (id: string, publishAt: string, seen: string) =>
  (await api<{ data: Release }>(`/releases/${id}/schedule`, json('POST', { publish_at: publishAt, expected_updated_at: seen }))).data;
export const unscheduleRelease = async (id: string) => (await api<{ data: Release }>(`/releases/${id}/unschedule`, json('POST'))).data;
export const publishRelease = (id: string, skipFailed: boolean, seen: string) =>
  api<{ data: Release; skipped?: ReleaseSkipped[] }>(
    `/releases/${id}/publish`,
    json('POST', { skip_failed: skipFailed, expected_updated_at: seen }),
  );

export function inTab(release: Pick<Release, 'status'>, tab: ReleaseFilter): boolean {
  if (tab === 'all') return true;
  if (tab === 'joinable') return release.status === 'open' || release.status === 'scheduled';
  // A release that is publishing right now is still on its way out of Scheduled.
  if (tab === 'scheduled') return release.status === 'scheduled' || release.status === 'publishing';
  return release.status === tab;
}

export function tabCount(counts: ReleaseCounts | undefined, tab: ReleaseFilter): number | undefined {
  if (!counts) return undefined;
  if (tab === 'all') return counts.open + counts.scheduled + counts.publishing + counts.published + counts.failed;
  if (tab === 'joinable') return counts.open + counts.scheduled;
  if (tab === 'scheduled') return counts.scheduled + counts.publishing;
  return counts[tab];
}

// "4 of 5 ready" under the release name in the list.
export function readiness(release: Pick<Release, 'status' | 'entry_count' | 'ready_count'>): string {
  if (release.entry_count === 0) return 'No entries yet';
  // Readiness means nothing once published, and an entry skipped by
  // Publish the rest stays in the release, so give the count alone.
  if (release.status === 'published') return release.entry_count === 1 ? '1 entry' : `${release.entry_count} entries`;
  if (release.ready_count === release.entry_count) return release.entry_count === 1 ? 'Ready' : `All ${release.entry_count} ready`;
  return `${release.ready_count} of ${release.entry_count} ready`;
}

type Who = HasEditOwn & { id: string };

// Adding, re-pinning and removing entries of a scheduled release need the right
// to publish them. Every entry a user without edit_any sees is their own, so
// publish_own answers for it.
export function mayChangeEntries(who: HasEditOwn, release: Pick<Release, 'status'>): boolean {
  return can(who, 'entries:edit_own') && (release.status !== 'scheduled' || can(who, 'entries:publish_own'));
}

// Removing an entry: the release owner, a user who may edit any entry, or one
// who may edit that entry. Every entry a user without edit_any sees is their own.
export function mayRemove(who: Who, release: Pick<Release, 'owner_id' | 'status'>, stage: string): boolean {
  return mayChangeEntries(who, release) && (release.owner_id === who.id || can(who, 'entries:edit_any') || mayEditOwn(who, stage));
}

// Choosing the pinned or the latest version needs permission to edit the
// entry in its current stage; owning the release is not enough.
export function mayChooseVersion(who: HasEditOwn, release: Pick<Release, 'status'>, stage: string): boolean {
  return mayChangeEntries(who, release) && mayEditOwn(who, stage);
}

// Renaming and deleting: the owner, or a user who may edit any entry.
export function mayManage(who: Who, release: Pick<Release, 'owner_id'>): boolean {
  return release.owner_id === who.id || can(who, 'entries:edit_any');
}
