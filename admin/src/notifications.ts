import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';

export type NotificationPage = components['schemas']['NotificationPage'];
export type NotificationPreferences = components['schemas']['NotificationPreferences'];
export const NOTIFICATION_PAGE_SIZE = 25;
export const notificationKeys = {
  all: ['notifications'] as const,
  list: (page: number, unread: boolean) => ['notifications', 'list', { page, unread, limit: 26 }] as const,
  preferences: ['notifications', 'preferences'] as const,
};
export const notificationListQuery = (page: number, unread: boolean) => queryOptions({
  queryKey: notificationKeys.list(page, unread),
  queryFn: async ({ signal }) => (await api<{ data: NotificationPage }>(`/notifications?${new URLSearchParams({ limit: '26', offset: String((page - 1) * NOTIFICATION_PAGE_SIZE), unread: String(unread) })}`, { signal })).data,
});
export const notificationPreferencesQuery = queryOptions({
  queryKey: notificationKeys.preferences,
  queryFn: async ({ signal }) => (await api<{ data: NotificationPreferences }>('/me/notification-preferences', { signal })).data,
});
export function markNotificationsRead(ids?: string[], fetcher?: Fetcher) {
  return api('/notifications', { method: 'PATCH', body: JSON.stringify(ids ? { ids } : { all: true }) }, fetcher);
}
export const NotificationSettingsSchema = z.object({
  email_enabled: z.boolean(), token_expiring: z.boolean(), drafts_digest: z.boolean(), quiet_enabled: z.boolean(),
  start: z.string(), end: z.string(), time_zone: z.string().trim(),
}).superRefine((values, ctx) => {
  if (!values.quiet_enabled) return;
  for (const field of ['start', 'end'] as const) {
    if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(values[field])) ctx.addIssue({ code: 'custom', path: [field], message: 'Enter a time in HH:MM format.' });
  }
  if (values.start === values.end) ctx.addIssue({ code: 'custom', path: ['end'], message: 'Choose a different end time.' });
});
export type NotificationSettingsValues = z.infer<typeof NotificationSettingsSchema>;
export function notificationSettingsValues(prefs: NotificationPreferences): NotificationSettingsValues {
  return {
    email_enabled: prefs.email_enabled !== false,
    token_expiring: prefs.events?.['token.expiring'] !== false,
    drafts_digest: prefs.events?.['drafts.digest'] === true,
    quiet_enabled: !!prefs.quiet_hours,
    start: prefs.quiet_hours?.start ?? '22:00', end: prefs.quiet_hours?.end ?? '08:00',
    time_zone: prefs.quiet_hours?.time_zone || Intl.DateTimeFormat().resolvedOptions().timeZone,
  };
}
export function notificationSettingsInput(values: NotificationSettingsValues, previous: NotificationPreferences): NotificationPreferences {
  const parsed = NotificationSettingsSchema.parse(values);
  return { email_enabled: parsed.email_enabled, events: { ...previous.events, 'token.expiring': parsed.token_expiring, 'drafts.digest': parsed.drafts_digest },
    quiet_hours: parsed.quiet_enabled ? { start: parsed.start, end: parsed.end, time_zone: parsed.time_zone } : null };
}
export async function saveNotificationPreferences(values: NotificationSettingsValues, previous: NotificationPreferences, fetcher?: Fetcher): Promise<NotificationPreferences> {
  return (await api<{ data: NotificationPreferences }>('/me/notification-preferences', { method: 'PUT', body: JSON.stringify(notificationSettingsInput(values, previous)) }, fetcher)).data;
}
