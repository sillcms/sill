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

export type CDNTestResult = components['schemas']['CDNTestResult'];
export type PurgeResult = components['schemas']['PurgeResult'];

export function setCDNPurge(enabled: boolean, fetcher?: Fetcher) {
  return api<{ data: CacheStatus }>(
    '/cache/cdn',
    { method: 'PUT', body: JSON.stringify({ enabled }) },
    fetcher,
  ).then((r) => r.data);
}

export function testCDNConnection(fetcher?: Fetcher) {
  return api<{ data: CDNTestResult }>('/cache/cdn/test', { method: 'POST' }, fetcher).then((r) => r.data);
}

const cdnErrorText: Record<NonNullable<CDNTestResult['error']>, string> = {
  unauthorized: 'The CDN refused the credentials. Check CDN_PURGE_AUTH and its permissions.',
  not_found: 'The CDN did not find the purge address. Check CDN_PURGE_URL.',
  rate_limited: 'The CDN is limiting requests. Try again later.',
  rejected: 'The CDN rejected the purge request. Check CDN_PURGE_FIELD and CDN_PURGE_METHOD.',
  redirected: 'The CDN answered with a redirect. Check CDN_PURGE_URL.',
  cdn_error: 'The CDN had an error. Try again later.',
  timeout: 'The CDN did not answer in time.',
  unreachable: 'Could not reach the CDN. Check CDN_PURGE_URL and the network.',
};

export function cdnTestResultMessage(result: CDNTestResult): string {
  if (result.ok) return 'Connection works. The CDN accepted a test purge.';
  return result.error ? cdnErrorText[result.error] : 'The connection test failed.';
}

export function cdnTestErrorMessage(err: unknown): string {
  if (!(err instanceof ApiError)) return 'Could not reach the server.';
  if (err.status === 429) {
    const raw = typeof err.problem.detail === 'string' ? err.problem.detail.trim() : '';
    if (!raw) return 'The connection was tested recently. Wait a minute and try again.';
    const sentence = raw.charAt(0).toUpperCase() + raw.slice(1);
    return sentence.endsWith('.') ? sentence : `${sentence}.`;
  }
  return err.status < 500 ? err.message : 'Could not test the connection. Try again.';
}

export function purgeStatusLabel(purge: PurgeResult | null): string {
  if (!purge) return 'None yet';
  if (purge.status === 'running') return 'Running';
  return purge.status === 'succeeded' ? 'Succeeded' : 'Failed';
}
