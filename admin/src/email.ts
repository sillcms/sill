import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import type { BadgeTone } from './ui/Badge';

export type EmailSettings = components['schemas']['EmailSettings'];
export type EmailDomainCheck = components['schemas']['EmailDomainCheck'];
export type EmailDomainRecord = components['schemas']['EmailDomainRecord'];
export type EmailMail = components['schemas']['EmailMail'];
export type EmailPreview = components['schemas']['EmailPreview'];
export type EmailFailure = components['schemas']['EmailFailure'];
export type EmailTestResult = components['schemas']['EmailTestResult'];

export const EmailSearch = z.object({
  view: z.enum(['sender', 'mails', 'failures']).default('sender').catch('sender'),
});
export type EmailView = z.infer<typeof EmailSearch>['view'];

const address = z.string().trim().max(254, 'Use at most 254 characters.')
  .refine((value) => value === '' || /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value), 'Enter one address, such as news@example.com.');

export const SenderSchema = z.object({
  sender_name: z.string().trim().max(100, 'Use at most 100 characters.'),
  sender_address: address,
  reply_to: address,
  dkim_selector: z.string().trim().max(100, 'Use at most 100 characters.'),
});
export type SenderValues = z.infer<typeof SenderSchema>;

export function senderValues({ sender_name, sender_address, reply_to, dkim_selector }: EmailSettings): SenderValues {
  return { sender_name, sender_address, reply_to, dkim_selector };
}

// The sender as people see it in their inbox, or '' when there is no address.
export function senderLine(s: EmailSettings): string {
  const from = s.sender_address || s.default_address;
  const name = s.sender_name || s.default_name;
  return from && name ? `${name} <${from}>` : from;
}

export const DRIVER_STATE = {
  smtp: { label: 'On', tone: 'ok', text: 'Mail goes out through SMTP, as set in the server’s configuration.' },
  log: { label: 'Log only', tone: 'warn', text: 'Mail is written to the server’s log and reaches nobody. This is for development.' },
  off: { label: 'Off', tone: 'default', text: 'The server sends no mail. Notifications stay in the admin.' },
} satisfies Record<string, { label: string; tone: BadgeTone; text: string }>;

export const RECORD_STATUS = {
  found: { label: 'Found', tone: 'ok' },
  missing: { label: 'Missing', tone: 'err' },
  wrong: { label: 'Wrong', tone: 'warn' },
  unknown: { label: 'Not checked', tone: 'default' },
} satisfies Record<EmailDomainRecord['status'], { label: string; tone: BadgeTone }>;

export const EMAIL_FAILURES_SHOWN = 20;

export const emailKeys = {
  all: ['email'] as const,
  settings: () => [...emailKeys.all, 'settings'] as const,
  mails: () => [...emailKeys.all, 'mails'] as const,
  previews: () => [...emailKeys.all, 'previews'] as const,
  failures: () => [...emailKeys.all, 'failures'] as const,
};

export const emailSettingsQuery = queryOptions({
  queryKey: emailKeys.settings(),
  queryFn: async ({ signal }) => (await api<{ data: EmailSettings }>('/integrations/email', { signal })).data,
});
export function getEmailMails(signal: AbortSignal | null = null) {
  return api<{ data: EmailMail[] }>('/integrations/email/events', { signal }).then((r) => r.data);
}
export const emailMailsQuery = queryOptions({
  queryKey: emailKeys.mails(),
  queryFn: ({ signal }) => getEmailMails(signal),
});
export const emailPreviewsQuery = queryOptions({
  queryKey: emailKeys.previews(),
  queryFn: async ({ signal }) => (await api<{ data: EmailPreview[] }>('/integrations/email/previews', { signal })).data,
});
export const emailFailuresQuery = queryOptions({
  queryKey: emailKeys.failures(),
  queryFn: async ({ signal }) => (await api<{ data: EmailFailure[] }>(`/integrations/email/failures?limit=${EMAIL_FAILURES_SHOWN}`, { signal })).data,
});

export function saveSender(values: SenderValues) {
  return api<{ data: EmailSettings }>('/integrations/email', { method: 'PUT', body: JSON.stringify(values) }).then((r) => r.data);
}

export function saveEmailEvents(events: Record<string, boolean>) {
  return api<{ data: EmailMail[] }>('/integrations/email/events', { method: 'PUT', body: JSON.stringify({ events }) }).then((r) => r.data);
}

export function checkEmailDomain() {
  return api<{ data: EmailDomainCheck }>('/integrations/email/domain/check', { method: 'POST' }).then((r) => r.data);
}

export function sendTestEmail(key: string) {
  return api<{ data: EmailTestResult }>('/integrations/email/test', { method: 'POST', body: JSON.stringify({ key }) }).then((r) => r.data);
}
