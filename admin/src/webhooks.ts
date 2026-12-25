import { keepPreviousData, queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, ApiError } from './api';
import type { BadgeTone } from './ui/Badge';

export type Webhook = components['schemas']['Webhook'];
export type WebhookWithSecret = components['schemas']['WebhookWithSecret'];
export type Delivery = components['schemas']['WebhookDelivery'];
export type DeliveryDetail = components['schemas']['WebhookDeliveryDetail'];

export const WEBHOOK_PAGE_SIZE = 20;
export const webhookEvents = ['entry.published', 'entry.updated', 'entry.unpublished', 'entry.deleted'] as const;
// The words of the form, in the order of an entry's life.
export const EVENT_HELP: Record<(typeof webhookEvents)[number], string> = {
  'entry.published': 'An entry goes live',
  'entry.updated': 'A live entry changes',
  'entry.unpublished': 'A live entry is taken down',
  'entry.deleted': 'A live entry is deleted',
};
export const deliveryStatuses = ['delivered', 'failed', 'pending', 'waiting', 'dropped'] as const;

export const WebhookSearch = z.object({
  view: z.enum(['endpoints', 'deliveries']).default('endpoints').catch('endpoints'),
  page: z.number().int().positive().default(1).catch(1),
  endpoint: z.string().uuid().optional().catch(undefined),
  result: z.enum(deliveryStatuses).optional().catch(undefined),
  delivery: z.number().int().positive().optional().catch(undefined),
});
export type WebhookFilters = z.infer<typeof WebhookSearch>;

export const WebhookSchema = z.object({
  name: z.string().trim().max(100, 'Use at most 100 characters.'),
  url: z.string().max(2000).refine((value) => {
    try {
      const url = new URL(value);
      return url.protocol === 'https:' && !!url.hostname && !url.username && !url.password;
    } catch {
      return false;
    }
  }, 'Enter an absolute HTTPS URL without credentials.'),
  events: z.array(z.enum(webhookEvents)).min(1, 'Choose at least one event.'),
  languages: z.array(z.string()),
});
export type WebhookValues = z.infer<typeof WebhookSchema>;

export const webhookKeys = {
  all: ['webhooks'] as const,
  lists: () => [...webhookKeys.all, 'list'] as const,
  list: (page: number, size: number) => [...webhookKeys.lists(), { page, size }] as const,
  deliveries: () => [...webhookKeys.all, 'deliveries'] as const,
  deliveryList: (filters: Pick<WebhookFilters, 'page' | 'endpoint' | 'result'>) => [...webhookKeys.deliveries(), 'list', filters] as const,
  delivery: (id: number) => [...webhookKeys.deliveries(), 'detail', id] as const,
};

// One row more than a page shows says whether there is a next page.
const pageParams = (page: number, size: number) => `limit=${size + 1}&offset=${(page - 1) * size}`;

export const webhooksQuery = (page: number, size = WEBHOOK_PAGE_SIZE) => queryOptions({
  queryKey: webhookKeys.list(page, size),
  queryFn: async ({ signal }) => (await api<{ data: Webhook[] }>(`/webhooks?${pageParams(page, size)}`, { signal })).data,
  placeholderData: keepPreviousData,
});

// Names the endpoints in the log, also when the log shows another page.
export const webhookNamesQuery = webhooksQuery(1, 99);

export const deliveriesQuery = ({ page, endpoint, result }: Pick<WebhookFilters, 'page' | 'endpoint' | 'result'>) => queryOptions({
  queryKey: webhookKeys.deliveryList({ page, endpoint, result }),
  queryFn: async ({ signal }) => {
    const params = new URLSearchParams(pageParams(page, WEBHOOK_PAGE_SIZE));
    if (endpoint) params.set('endpoint_id', endpoint);
    if (result) params.set('status', result);
    return (await api<{ data: Delivery[] }>(`/webhooks/deliveries?${params}`, { signal })).data;
  },
  placeholderData: keepPreviousData,
  // A first attempt takes seconds, a retry can be hours away.
  refetchInterval: (query) => (query.state.data?.some((d) => d.status === 'pending' && d.attempts === 0) ? 3_000 : false),
});

export const deliveryQuery = (id: number) => queryOptions({
  queryKey: webhookKeys.delivery(id),
  queryFn: async ({ signal }) => (await api<{ data: DeliveryDetail }>(`/webhooks/deliveries/${id}`, { signal })).data,
  refetchInterval: (query) => (query.state.data?.status === 'pending' ? 1_000 : false),
});

const post = async <T>(path: string, body?: unknown, key?: string) =>
  (await api<{ data: T }>(path, {
    method: 'POST',
    ...(key && { headers: { 'Idempotency-Key': key } }),
    ...(body !== undefined && { body: JSON.stringify(body) }),
  })).data;

export const createWebhook = (values: WebhookValues, key: string) => post<WebhookWithSecret>('/webhooks', WebhookSchema.parse(values), key);
export const updateWebhook = async (id: string, values: WebhookValues) =>
  (await api<{ data: Webhook }>(`/webhooks/${id}`, { method: 'PUT', body: JSON.stringify(WebhookSchema.parse(values)) })).data;
export const deleteWebhook = (id: string) => api<void>(`/webhooks/${id}`, { method: 'DELETE' });
export const enableWebhook = (id: string, sendWaiting: boolean) => post<Webhook>(`/webhooks/${id}/enable`, { send_waiting: sendWaiting });
export const disableWebhook = (id: string) => post<Webhook>(`/webhooks/${id}/disable`);
export const rotateWebhookSecret = (id: string) => post<WebhookWithSecret>(`/webhooks/${id}/rotate-secret`);
export const endPreviousWebhookSecret = (id: string) => api<void>(`/webhooks/${id}/previous-secret`, { method: 'DELETE' });
export const testWebhook = (id: string) => post<Delivery>(`/webhooks/${id}/test`);
export const retryDelivery = (id: number) => post<Delivery>(`/webhooks/deliveries/${id}/retry`);

// The API answers 409 with what has to happen first.
export const refusalText = (what: string) => (error: Error) =>
  error instanceof ApiError && error.status === 409 ? `${what}: ${error.message}.` : `${what}.`;

export const webhookName = (hook: Pick<Webhook, 'name' | 'url'>) => hook.name || hook.url;

export const RESULT_LABELS: Record<Delivery['status'], string> = {
  delivered: 'Delivered',
  failed: 'Failed',
  pending: 'Queued or retrying',
  waiting: 'Waiting',
  dropped: 'Not sent',
};

export function deliveryResult({ status, attempts }: Pick<Delivery, 'status' | 'attempts'>): { label: string; tone: BadgeTone } {
  if (status === 'pending') return attempts > 0 ? { label: 'Retrying', tone: 'warn' } : { label: 'Queued', tone: 'info' };
  return { label: RESULT_LABELS[status], tone: status === 'delivered' ? 'ok' : status === 'failed' ? 'err' : 'default' };
}

export const formatDuration = (ms: number) => (ms < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(1)} s`);
export const eventCount = (count: number) => `${count} ${count === 1 ? 'event' : 'events'}`;
