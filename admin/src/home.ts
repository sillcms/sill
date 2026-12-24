import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { ApiError, api } from './api';
import type { Entry, EntryPage } from './entries';

export type PipelineCounts = components['schemas']['PipelineCounts'];
export type MyAssignments = components['schemas']['MyAssignments'];
export type SetupChecklist = components['schemas']['SetupChecklist'];
export type PublishingSummary = components['schemas']['PublishingSummary'];
export type CacheStats = components['schemas']['CacheStats'];
export type HealthReport = components['schemas']['HealthReport'];
export type DeployLiveState = components['schemas']['DeployLiveState'];
export type DeployRun = components['schemas']['Deploy'];

export const homeKeys = {
  all: ['home'] as const,
  pipeline: (lang: string | undefined) => [...homeKeys.all, 'pipeline', { lang }] as const,
  assignments: () => [...homeKeys.all, 'assignments'] as const,
  week: (lang: string | undefined) => [...homeKeys.all, 'week', { lang }] as const,
  metrics: () => [...homeKeys.all, 'metrics'] as const,
  cacheStats: () => [...homeKeys.all, 'cache-stats'] as const,
  health: () => [...homeKeys.all, 'health'] as const,
  setup: () => [...homeKeys.all, 'setup'] as const,
  live: () => [...homeKeys.all, 'live'] as const,
};

export const pipelineCountsQuery = (lang: string | undefined) =>
  queryOptions({
    queryKey: homeKeys.pipeline(lang),
    queryFn: async ({ signal }) =>
      (await api<{ data: PipelineCounts }>(`/entries/counts${lang ? `?lang=${encodeURIComponent(lang)}` : ''}`, { signal })).data,
  });

export const myAssignmentsQuery = queryOptions({
  queryKey: homeKeys.assignments(),
  queryFn: async ({ signal }) => (await api<{ data: MyAssignments }>('/me/assignments', { signal })).data,
});

// The window is worked out on every fetch, so a refetch after a day on an open
// tab asks for the days that are now ahead, not the ones from when it mounted.
export const publishWindowQuery = (lang: string | undefined) =>
  queryOptions({
    queryKey: homeKeys.week(lang),
    queryFn: ({ signal }) => {
      const { from, to } = upcomingWindow(new Date());
      const params = new URLSearchParams({ limit: '20', publish_from: from, publish_to: to, sort: 'scheduled_at' });
      if (lang) params.set('lang', lang);
      return api<EntryPage>(`/entries?${params}`, { signal });
    },
  });

export const publishingSummaryQuery = queryOptions({
  queryKey: homeKeys.metrics(),
  queryFn: async ({ signal }) => (await api<{ data: PublishingSummary }>('/metrics/summary?days=7', { signal })).data,
});

export const cacheStatsQuery = queryOptions({
  queryKey: homeKeys.cacheStats(),
  queryFn: async ({ signal }) => (await api<{ data: CacheStats }>('/cache/stats?days=7', { signal })).data,
});

export const healthReportQuery = queryOptions({
  queryKey: homeKeys.health(),
  queryFn: async ({ signal }) => (await api<{ data: HealthReport }>('/health', { signal })).data,
});

export const setupChecklistQuery = queryOptions({
  queryKey: homeKeys.setup(),
  queryFn: async ({ signal }) => (await api<{ data: SetupChecklist }>('/setup', { signal })).data,
});

export function dismissSetupChecklist() {
  return api<{ data: SetupChecklist }>('/setup/dismiss', { method: 'POST' }).then((r) => r.data);
}

export const liveDeployQuery = queryOptions({
  queryKey: homeKeys.live(),
  queryFn: async ({ signal }) => (await api<{ data: DeployLiveState }>('/deploys/live', { signal })).data,
});

// The site's time zone is readable only with settings:manage, so the window
// does not depend on any zone: it runs from now to seven days ahead. The
// calendar-week count lives in the pipeline, where the server computes it in
// the site's zone.
export function upcomingWindow(now: Date): { from: string; to: string } {
  return { from: now.toISOString(), to: new Date(now.getTime() + 7 * 24 * 60 * 60 * 1000).toISOString() };
}

// The assignments endpoint returns at most this many entries per list, so a
// list of this length may be a part of a longer one.
export const ASSIGNED_CAP = 20;

export function cappedCount(shown: number): string {
  return shown >= ASSIGNED_CAP ? `${ASSIGNED_CAP}+` : String(shown);
}

export function scheduledTime(entry: Entry): string | undefined {
  return entry.scheduled_kind === 'change' ? entry.draft_publish_at : entry.publish_at;
}

export function durationText(ms: number | null): string {
  if (ms === null) return 'Not recorded';
  const seconds = Math.max(1, Math.round(ms / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  return rest === 0 ? `${minutes}m` : `${minutes}m ${rest}s`;
}

export function isForbidden(error: unknown): boolean {
  return error instanceof ApiError && error.status === 403;
}
