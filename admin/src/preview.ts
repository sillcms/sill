import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';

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
