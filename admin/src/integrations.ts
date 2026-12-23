import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type Integration = components['schemas']['Integration'];
export type IntegrationDirectory = components['schemas']['IntegrationDirectory'];
export const IntegrationSearch = z.object({
  status: z.enum(['connected', 'attention', 'not_connected']).optional().catch(undefined),
  category: z.enum(['analytics', 'messaging', 'translation']).optional().catch(undefined),
});
export type IntegrationFilters = z.infer<typeof IntegrationSearch>;
export function integrationParams(filters: IntegrationFilters): URLSearchParams {
  const params = new URLSearchParams();
  if (filters.status) params.set('status', filters.status);
  if (filters.category) params.set('category', filters.category);
  return params;
}
export const integrationKeys = {
  all: ['integrations'] as const,
  directory: (filters: IntegrationFilters) => [...integrationKeys.all, filters] as const,
};

export const integrationsQuery = (filters: IntegrationFilters) => queryOptions({
  queryKey: integrationKeys.directory(filters),
  queryFn: async ({ signal }) => (await api<{ data: IntegrationDirectory }>(`/integrations?${integrationParams(filters)}`, { signal })).data,
});
