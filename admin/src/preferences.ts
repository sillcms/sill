import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type UserPreferences = components['schemas']['UserPreferences'];

export const preferenceKeys = {
  mine: ['preferences', 'mine'] as const,
};

export const preferencesQuery = queryOptions({
  queryKey: preferenceKeys.mine,
  queryFn: async ({ signal }) => (await api<{ data: UserPreferences }>('/me/preferences', { signal })).data,
});

export async function savePreferences(preferences: UserPreferences): Promise<UserPreferences> {
  return (await api<{ data: UserPreferences }>('/me/preferences', { method: 'PUT', body: JSON.stringify(preferences) })).data;
}
