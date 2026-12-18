import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type AnalyticsConnection = components['schemas']['AnalyticsConnection'];
export type AnalyticsConnectionInput = components['schemas']['AnalyticsConnectionInput'];
export type AnalyticsStatus = components['schemas']['AnalyticsConnectionStatus'];

export const analyticsKeys = {
  all: ['analytics'] as const,
  connection: () => [...analyticsKeys.all, 'connection'] as const,
  status: () => [...analyticsKeys.all, 'status'] as const,
};

export const analyticsConnectionQuery = queryOptions({
  queryKey: analyticsKeys.connection(),
  queryFn: async ({ signal }) => (await api<{ data: AnalyticsConnection }>('/integrations/analytics', { signal })).data,
});

export const analyticsStatusQuery = queryOptions({
  queryKey: analyticsKeys.status(),
  queryFn: async ({ signal }) => (await api<{ data: AnalyticsStatus }>('/integrations/analytics/status', { signal })).data,
});

export const ANALYTICS_PROVIDERS = [{ value: 'plausible', label: 'Plausible' }] as const;

// The same rule as settings.analyticsSiteIDRe in the API.
const siteIdPattern = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$/;
export const SITE_ID_FORMAT = 'Enter the site ID as a lowercase domain without https:// or a path, such as example.com.';

export const AnalyticsFormSchema = z.object({
  provider: z.enum(['plausible']),
  site_id: z.string().max(253, SITE_ID_FORMAT).regex(siteIdPattern, SITE_ID_FORMAT),
  show_home_card: z.boolean(),
});
export type AnalyticsFormValues = z.infer<typeof AnalyticsFormSchema>;

export function analyticsFormValues(connection: AnalyticsConnection | undefined): AnalyticsFormValues {
  return { provider: connection?.provider ?? 'plausible', site_id: connection?.site_id ?? '', show_home_card: connection?.show_home_card ?? false };
}

export function saveAnalytics(input: AnalyticsConnectionInput) {
  return api<{ data: AnalyticsConnection }>('/integrations/analytics', { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

export const disconnectAnalytics = () => saveAnalytics({ provider: null });

export function providerLabel(provider: AnalyticsStatus['provider']): string {
  return ANALYTICS_PROVIDERS.find((p) => p.value === provider)?.label ?? 'Analytics';
}

