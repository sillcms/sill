import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';

export type PublishingHostStatus = components['schemas']['PublishingHostStatus'];
export type PublishingHostConnection = components['schemas']['PublishingHostConnection'];
export type PublishingHostEnvironment = components['schemas']['PublishingHostEnvironment'];
export type PublishingHostProject = components['schemas']['PublishingHostProject'];
export type PublishingHostTestResult = components['schemas']['PublishingHostTestResult'];

export const publishingHostKeys = {
  all: ['publishing-host'] as const,
  status: () => [...publishingHostKeys.all, 'status'] as const,
};

export const publishingHostStatusQuery = queryOptions({
  queryKey: publishingHostKeys.status(),
  queryFn: async ({ signal }) => (await api<{ data: PublishingHostStatus }>('/integrations/publishing', { signal })).data,
});

export function testPublishingHostKey(input: { key: string; account_id: string }, fetcher?: Fetcher) {
  return api<{ data: PublishingHostTestResult }>(
    '/integrations/publishing/test',
    { method: 'POST', body: JSON.stringify({ kind: 'cloudflare', ...input }) },
    fetcher,
  ).then((r) => r.data);
}

export function connectPublishingHost(input: { key: string; account_id: string; project: string }, fetcher?: Fetcher) {
  return api<{ data: PublishingHostConnection }>(
    '/integrations/publishing/connection',
    { method: 'PUT', body: JSON.stringify({ kind: 'cloudflare', ...input }) },
    fetcher,
  ).then((r) => r.data);
}

export function updatePublishingHostSettings(input: { auto_publish: boolean; enabled: boolean }, fetcher?: Fetcher) {
  return api<{ data: PublishingHostConnection }>(
    '/integrations/publishing/connection/settings',
    { method: 'PUT', body: JSON.stringify(input) },
    fetcher,
  ).then((r) => r.data);
}

export function disconnectPublishingHost(fetcher?: Fetcher) {
  return api<void>('/integrations/publishing/connection', { method: 'DELETE' }, fetcher);
}

export function replacePublishingHostKey(key: string, fetcher?: Fetcher) {
  return api<void>('/integrations/publishing/connection/replace-key', { method: 'POST', body: JSON.stringify({ key }) }, fetcher);
}
