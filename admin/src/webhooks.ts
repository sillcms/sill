import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { TOOL_PAGE_SIZE, toolKeys } from './tools';

export type Webhook = components['schemas']['Webhook'];
export const webhookEvents = ['entry.published', 'entry.updated', 'entry.unpublished', 'entry.deleted'] as const;
export const WebhookSchema = z.object({
  url: z.string().max(2000).refine((value) => {
    try { const url = new URL(value); return url.protocol === 'https:' && !!url.hostname && !url.username && !url.password; } catch { return false; }
  }, 'Enter an absolute HTTPS URL without credentials.'),
  events: z.array(z.enum(webhookEvents)).min(1, 'Choose at least one event.'),
  secret: z.string().min(16, 'Use at least 16 characters.').max(256),
});
export type WebhookValues = z.infer<typeof WebhookSchema>;
export const webhooksQuery = (page: number) => queryOptions({
  queryKey: [...toolKeys.all, 'webhooks', page],
  queryFn: async ({ signal }) => (await api<{ data: Webhook[] }>(`/webhooks?limit=${TOOL_PAGE_SIZE + 1}&offset=${(page - 1) * TOOL_PAGE_SIZE}`, { signal })).data,
});
export const createWebhook = async (values: WebhookValues, key: string) => (await api<{ data: Webhook }>('/webhooks', { method: 'POST', headers: { 'Idempotency-Key': key }, body: JSON.stringify(WebhookSchema.parse(values)) })).data;
export const deleteWebhook = (id: string) => api<void>(`/webhooks/${id}`, { method: 'DELETE' });
