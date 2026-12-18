import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { can, type HasCapabilities, type HasEditOwn, mayEditOwn } from './capabilities';

export type Release = components['schemas']['Release'];
export type ReleaseEntry = components['schemas']['ReleaseEntry'];
export type ReleaseCounts = components['schemas']['ReleaseCounts'];
export type ReleaseStatus = Release['status'];
export type ReleaseComparison = components['schemas']['ReleaseComparison'];
export type ReleaseSkipped = components['schemas']['ReleaseSkippedEntry'];
type ReleaseList = { data: Release[]; counts: ReleaseCounts };

export const RELEASE_TABS = ['open', 'scheduled', 'failed', 'published', 'all'] as const;
export type ReleaseTab = (typeof RELEASE_TABS)[number];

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
  list: () => [...releaseKeys.lists(), {}] as const,
  detail: (id: string) => [...releaseKeys.all, 'detail', id] as const,
  compare: (id: string, entryId: string) => [...releaseKeys.detail(id), 'compare', entryId] as const,
};

// The list endpoint has no status filter, so the tabs filter the newest 100.
export const releaseListQuery = queryOptions({
  queryKey: releaseKeys.list(),
  queryFn: ({ signal }) => api<ReleaseList>('/releases?limit=100', { signal }),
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

const json = (method: string, body?: unknown): RequestInit => ({
  method,
  ...(body !== undefined && { body: JSON.stringify(body) }),
});

export const createRelease = async (name: string) => (await api<{ data: Release }>('/releases', json('POST', { name }))).data;
export const renameRelease = async (id: string, name: string) =>
  (await api<{ data: Release }>(`/releases/${id}`, json('PATCH', { name }))).data;
export const deleteRelease = (id: string) => api<void>(`/releases/${id}`, json('DELETE'));
export const addToRelease = async (id: string, entryId: string) =>
  (await api<{ data: Release }>(`/releases/${id}/entries`, json('POST', { entry_id: entryId }))).data;
export const removeFromRelease = (id: string, entryId: string) => api<void>(`/releases/${id}/entries/${entryId}`, json('DELETE'));
export const chooseVersion = async (id: string, entryId: string, use: 'latest' | 'pinned') =>
  (await api<{ data: Release }>(`/releases/${id}/entries/${entryId}`, json('PUT', { use }))).data;
export const scheduleRelease = async (id: string, publishAt: string) =>
  (await api<{ data: Release }>(`/releases/${id}/schedule`, json('POST', { publish_at: publishAt }))).data;
export const unscheduleRelease = async (id: string) => (await api<{ data: Release }>(`/releases/${id}/unschedule`, json('POST'))).data;
export const publishRelease = (id: string, skipFailed = false) =>
  api<{ data: Release; skipped?: ReleaseSkipped[] }>(`/releases/${id}/publish`, json('POST', { skip_failed: skipFailed }));

export function inTab(release: Pick<Release, 'status'>, tab: ReleaseTab): boolean {
  if (tab === 'all') return true;
  // A release that is publishing right now is still on its way out of Scheduled.
  if (tab === 'scheduled') return release.status === 'scheduled' || release.status === 'publishing';
  return release.status === tab;
}

export function tabCount(counts: ReleaseCounts | undefined, tab: ReleaseTab): number | undefined {
  if (!counts) return undefined;
  if (tab === 'all') return counts.open + counts.scheduled + counts.publishing + counts.published + counts.failed;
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

// The API shows a user without entries:edit_any only their own entries in a
// release, so such a user cannot tell whether it also holds someone else's.
// Scheduling and publishing need permission to publish every entry, so only
// entries:publish_any can be sure of that.
export function mayPublishAll(who: HasCapabilities): boolean {
  return can(who, 'entries:publish_any');
}

// Removing an entry: the release owner, a user who may edit any entry, or one
// who may edit that entry. Every entry a user without edit_any sees is their own.
export function mayRemove(who: Who, release: Pick<Release, 'owner_id'>, stage: string): boolean {
  return release.owner_id === who.id || can(who, 'entries:edit_any') || mayEditOwn(who, stage);
}

// Renaming and deleting: the owner, or a user who may edit any entry.
export function mayManage(who: Who, release: Pick<Release, 'owner_id'>): boolean {
  return release.owner_id === who.id || can(who, 'entries:edit_any');
}

// Releases an entry can join: entries can be added only to open or scheduled ones.
export function joinable<T extends Pick<Release, 'status'>>(releases: readonly T[]): T[] {
  return releases.filter((r) => r.status === 'open' || r.status === 'scheduled');
}
