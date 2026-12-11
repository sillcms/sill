import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { ApiError, api, type Fetcher } from './api';

export type CacheStatus = components['schemas']['CacheStatus'];
export type CacheClearActor = components['schemas']['CacheClearActor'];

export const cacheKeys = {
  all: ['cache'] as const,
  status: () => [...cacheKeys.all, 'status'] as const,
};

export const cacheStatusQuery = queryOptions({
  queryKey: cacheKeys.status(),
  queryFn: async ({ signal }) => (await api<{ data: CacheStatus }>('/cache', { signal })).data,
});

export function clearSiteCache(fetcher?: Fetcher) {
  return api<{ data: CacheStatus }>('/cache/clear', { method: 'POST' }, fetcher).then((r) => r.data);
}

export function cacheActorLabel(actor: CacheClearActor | null): string {
  if (!actor) return 'Former user';
  const name = actor.name.trim();
  return name || actor.email;
}

export function clearCacheErrorMessage(err: unknown): string {
  if (!(err instanceof ApiError)) return 'Could not reach the server.';
  if (err.status === 429) {
    const raw = typeof err.problem.detail === 'string' ? err.problem.detail.trim() : '';
    if (!raw) return 'The cache was cleared recently. Wait a minute and try again.';
    const sentence = raw.charAt(0).toUpperCase() + raw.slice(1);
    return sentence.endsWith('.') ? sentence : `${sentence}.`;
  }
  return err.status < 500 ? err.message : 'Could not clear the cache. Try again.';
}
