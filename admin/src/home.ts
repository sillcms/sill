import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { ApiError, api } from './api';
import type { Entry, EntryPage } from './entries';

export type PipelineCounts = components['schemas']['PipelineCounts'];
export type MyAssignments = components['schemas']['MyAssignments'];
export type SetupChecklist = components['schemas']['SetupChecklist'];
export type PublishingSummary = components['schemas']['PublishingSummary'];
export type HealthReport = components['schemas']['HealthReport'];
export type DeployLiveState = components['schemas']['DeployLiveState'];
export type DeployRun = components['schemas']['Deploy'];

export const homeKeys = {
  all: ['home'] as const,
  pipeline: (lang: string | undefined) => [...homeKeys.all, 'pipeline', { lang }] as const,
  assignments: () => [...homeKeys.all, 'assignments'] as const,
  week: (lang: string | undefined, from: string, to: string) => [...homeKeys.all, 'week', { lang, from, to }] as const,
  metrics: () => [...homeKeys.all, 'metrics'] as const,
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

export const publishWindowQuery = (lang: string | undefined, from: string, to: string) =>
  queryOptions({
    queryKey: homeKeys.week(lang, from, to),
    queryFn: ({ signal }) => {
      const params = new URLSearchParams({ limit: '20', publish_from: from, publish_to: to, sort: 'publish_date' });
      if (lang) params.set('lang', lang);
      return api<EntryPage>(`/entries?${params}`, { signal });
    },
  });

export const publishingSummaryQuery = queryOptions({
  queryKey: homeKeys.metrics(),
  queryFn: async ({ signal }) => (await api<{ data: PublishingSummary }>('/metrics/summary?days=7', { signal })).data,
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

// The shell's site response does not carry the site's zone, so the dashboard
// week follows the browser's zone.
export function weekWindow(now: Date): { from: string; to: string } {
  const start = new Date(now);
  start.setHours(0, 0, 0, 0);
  start.setDate(start.getDate() - ((start.getDay() + 6) % 7));
  const end = new Date(start);
  end.setDate(end.getDate() + 6);
  end.setHours(23, 59, 59, 999);
  return { from: start.toISOString(), to: end.toISOString() };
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
