import { MutationObserver, type QueryClient, queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { latestValueWriter } from './editor/focus-mode';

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

type PreferenceWriter = (value: UserPreferences) => void;

const preferenceWriters = new WeakMap<QueryClient, Map<string, PreferenceWriter>>();

// One writer per signed-in user, shared by every editor mount: a write left
// running by an editor the user navigated away from still goes before the next
// editor's writes, so the last toggle is the stored one.
export function preferenceWriter(
  queryClient: QueryClient,
  userId: string,
  save: (value: UserPreferences) => Promise<UserPreferences> = savePreferences,
): PreferenceWriter {
  let byUser = preferenceWriters.get(queryClient);
  if (!byUser) {
    byUser = new Map();
    preferenceWriters.set(queryClient, byUser);
  }
  let writer = byUser.get(userId);
  if (!writer) {
    const observer = new MutationObserver(queryClient, {
      mutationFn: save,
      meta: { errorMessage: 'Could not save the focus mode preference.' },
    });
    writer = latestValueWriter(
      (value: UserPreferences) => observer.mutate(value),
      (saved) => queryClient.setQueryData(preferencesQuery.queryKey, saved),
    );
    byUser.set(userId, writer);
  }
  return writer;
}
