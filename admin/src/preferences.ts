import { MutationObserver, type QueryClient, queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { latestValueWriter } from './editor/focus-mode';
import { type PageOwner, pageOwner } from './session-expiry';

export type UserPreferences = components['schemas']['UserPreferences'];

export const preferenceKeys = {
  mine: ['preferences', 'mine'] as const,
};

export const preferencesQuery = queryOptions({
  queryKey: preferenceKeys.mine,
  queryFn: async ({ signal }) => (await api<{ data: UserPreferences }>('/me/preferences', { signal })).data,
});

// Sends the one field that changed, so a cached copy of the others that went
// stale cannot undo a change made in another tab.
export async function saveFocusMode(enabled: boolean): Promise<UserPreferences> {
  const body = { editor_focus_mode: enabled } satisfies UserPreferences;
  return (await api<{ data: UserPreferences }>('/me/preferences', { method: 'PATCH', body: JSON.stringify(body) })).data;
}

type FocusModeWriter = (enabled: boolean) => void;

const focusModeWriters = new WeakMap<QueryClient, { page: PageOwner; byUser: Map<string, FocusModeWriter> }>();

// One writer per signed-in user, shared by every editor mount: a write left
// running by an editor the user navigated away from still goes before the next
// editor's writes, so the last toggle is the stored one. A page that starts over
// gets new ones: a write of the page before never finishes.
export function focusModeWriter(
  queryClient: QueryClient,
  userId: string,
  save: (enabled: boolean) => Promise<UserPreferences> = saveFocusMode,
): FocusModeWriter {
  const page = pageOwner.get();
  const kept = focusModeWriters.get(queryClient);
  const byUser = kept?.page === page ? kept.byUser : new Map<string, FocusModeWriter>();
  if (kept?.byUser !== byUser) focusModeWriters.set(queryClient, { page, byUser });
  let writer = byUser.get(userId);
  if (!writer) {
    const observer = new MutationObserver(queryClient, {
      mutationFn: save,
      meta: { errorMessage: 'Could not save the focus mode preference.' },
    });
    writer = latestValueWriter(
      (enabled: boolean) => observer.mutate(enabled),
      (saved) => queryClient.setQueryData(preferencesQuery.queryKey, saved),
    );
    byUser.set(userId, writer);
  }
  return writer;
}
