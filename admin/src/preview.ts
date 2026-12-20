import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';
import type { EntryInput } from './entries';

export type CreatedPreviewLink = components['schemas']['CreatedPreviewLink'];

// An editor's own preview needs minutes, not the server's seven-day default
// for shared links: a copied or leaked URL stops working soon after.
export const EDITOR_PREVIEW_LIFETIME_MS = 60 * 60_000;

export function createPreviewLink(entryId: string, now = new Date(), fetcher?: Fetcher) {
  const init = {
    method: 'POST',
    body: JSON.stringify({ expires_at: new Date(now.getTime() + EDITOR_PREVIEW_LIFETIME_MS).toISOString() }),
  };
  return api<{ data: CreatedPreviewLink }>(`/entries/${entryId}/preview-links`, init, fetcher).then((r) => r.data);
}

export type PreviewLink = components['schemas']['PreviewLink'];

export const previewLinksQuery = (entryId: string) =>
  queryOptions({
    queryKey: ['entries', entryId, 'preview-links'] as const,
    queryFn: async ({ signal }) => (await api<{ data: PreviewLink[] }>(`/entries/${entryId}/preview-links`, { signal })).data,
  });

// Share links keep the server default expiry: they are for people outside the
// editor, so they live longer than the one-hour preview of your own draft.
export function sharePreviewLink(entryId: string) {
  return api<{ data: CreatedPreviewLink }>(`/entries/${entryId}/preview-links`, {
    method: 'POST',
    body: JSON.stringify({}),
  }).then((r) => r.data);
}

export function revokePreviewLink(entryId: string, linkId: string) {
  return api<{ data: PreviewLink }>(`/entries/${entryId}/preview-links/${linkId}`, { method: 'DELETE' }).then((r) => r.data);
}

export type LivePreview = components['schemas']['LivePreview'];

// Sends the editor's unsaved fields to the live preview. Nothing is saved; the
// same session and entry keep one address, so the frame reloads in place. The
// revision grows with every send from a pane; the server ignores one older than
// the draft it holds, so a slow request cannot put older text over newer.
export function sendLivePreview(entryId: string, input: EntryInput, revision: number, fetcher?: Fetcher) {
  return api<{ data: LivePreview }>(
    `/entries/${entryId}/live-preview`,
    { method: 'PUT', body: JSON.stringify(input), headers: { 'X-Live-Preview-Revision': String(revision) } },
    fetcher,
  ).then((r) => r.data);
}
