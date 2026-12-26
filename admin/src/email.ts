import { keepPreviousData, queryOptions } from '@tanstack/react-query';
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
export type EmailText = components['schemas']['EmailText'];
export type EmailMark = components['schemas']['EmailMark'];
export type EmailWebhook = components['schemas']['EmailWebhook'];

export const EmailSearch = z.object({
  view: z.enum(['sender', 'mails', 'failures']).default('sender').catch('sender'),
  // Key of the mail whose text is open, on the mails tab.
  mail: z.string().optional().catch(undefined),
  // Page of the marked addresses, or the one address to show, on the failures tab.
  page: z.number().int().positive().optional().catch(undefined),
  address: z.string().optional().catch(undefined),
});
export type EmailView = z.infer<typeof EmailSearch>['view'];
export type MarkFilters = { page: number; address: string | undefined };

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

export const MAX_SUBJECT = 150;
export const MAX_TEXT = 5000;

export function codePointCount(value: string): number {
  return [...value].length;
}

export const TextSchema = z.object({
  subject: z.string().trim().min(1, 'Enter a subject.').max(MAX_SUBJECT, `Use at most ${MAX_SUBJECT} characters.`),
  text: z.string().trim().min(1, 'Enter a text.').max(MAX_TEXT, `Use at most ${MAX_TEXT} characters.`),
});
export type TextValues = z.infer<typeof TextSchema>;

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
export const EMAIL_MARKS_PAGE_SIZE = 20;

export const MARK_REASON = {
  returned: 'Mail came back',
  spam: 'Marked mail as spam',
} satisfies Record<EmailMark['kind'], string>;

// What to choose at each provider, and which setting of the server takes its secret.
export const WEBHOOK_SETUP = {
  resend: { variable: 'RESEND_WEBHOOK_SECRET', secret: 'the signing secret of the webhook', events: 'email.bounced, email.complained and email.suppressed' },
  mailgun: { variable: 'MAILGUN_WEBHOOK_SIGNING_KEY', secret: 'the HTTP webhook signing key of your account', events: 'permanent failures and spam complaints' },
} satisfies Record<EmailWebhook['provider'], { variable: string; secret: string; events: string }>;

export const emailKeys = {
  all: ['email'] as const,
  settings: () => [...emailKeys.all, 'settings'] as const,
  mails: () => [...emailKeys.all, 'mails'] as const,
  previews: () => [...emailKeys.all, 'previews'] as const,
  texts: () => [...emailKeys.all, 'texts'] as const,
  textPreview: (key: string, values: TextValues) => [...emailKeys.all, 'text-preview', key, values] as const,
  failures: () => [...emailKeys.all, 'failures'] as const,
  marks: () => [...emailKeys.all, 'marks'] as const,
  markList: (filters: MarkFilters) => [...emailKeys.marks(), filters] as const,
};

export const emailSettingsQuery = queryOptions({
  queryKey: emailKeys.settings(),
  queryFn: async ({ signal }) => (await api<{ data: EmailSettings }>('/integrations/email', { signal })).data,
});
export const emailMailsQuery = queryOptions({
  queryKey: emailKeys.mails(),
  queryFn: async ({ signal }) => (await api<{ data: EmailMail[] }>('/integrations/email/events', { signal })).data,
});
export const emailPreviewsQuery = queryOptions({
  queryKey: emailKeys.previews(),
  queryFn: async ({ signal }) => (await api<{ data: EmailPreview[] }>('/integrations/email/previews', { signal })).data,
});
export const emailTextsQuery = queryOptions({
  queryKey: emailKeys.texts(),
  queryFn: async ({ signal }) => (await api<{ data: EmailText[] }>('/integrations/email/texts', { signal })).data,
});
// The server fills in a text that is not saved yet, so that the preview is what goes out.
export const emailTextPreviewQuery = (key: string, values: TextValues) => queryOptions({
  queryKey: emailKeys.textPreview(key, values),
  queryFn: async ({ signal }) => (await api<{ data: EmailPreview }>(`${textPath(key)}/preview`, { method: 'POST', body: JSON.stringify(values), signal })).data,
  placeholderData: keepPreviousData,
  retry: false,
});
export const emailFailuresQuery = queryOptions({
  queryKey: emailKeys.failures(),
  queryFn: async ({ signal }) => (await api<{ data: EmailFailure[] }>(`/integrations/email/failures?limit=${EMAIL_FAILURES_SHOWN}`, { signal })).data,
});

// One more than a page, which tells whether there is a next one.
export const emailMarksQuery = ({ page, address }: MarkFilters) => queryOptions({
  queryKey: emailKeys.markList({ page, address }),
  queryFn: async ({ signal }) => {
    const params = new URLSearchParams({ limit: String(EMAIL_MARKS_PAGE_SIZE + 1), offset: String((page - 1) * EMAIL_MARKS_PAGE_SIZE) });
    if (address) params.set('address', address);
    return (await api<{ data: EmailMark[] }>(`/integrations/email/marks?${params}`, { signal })).data;
  },
  placeholderData: keepPreviousData,
});

export function removeEmailMark(id: string) {
  return api<void>(`/integrations/email/marks/${id}`, { method: 'DELETE' });
}

export function saveSender(input: SenderValues & Pick<EmailSettings, 'updated_at'>) {
  return api<{ data: EmailSettings }>('/integrations/email', { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

const textPath = (key: string) => `/integrations/email/texts/${encodeURIComponent(key)}`;

export function saveEmailText(key: string, input: TextValues & Pick<EmailText, 'updated_at'>) {
  return api<{ data: EmailText }>(textPath(key), { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

export function restoreEmailText(key: string, updated_at: string) {
  return api<{ data: EmailText }>(`${textPath(key)}?${new URLSearchParams({ updated_at })}`, { method: 'DELETE' }).then((r) => r.data);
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
