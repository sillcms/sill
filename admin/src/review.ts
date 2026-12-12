import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';
import { entryKeys } from './entries';

export type Review = components['schemas']['Review'];
export type ReviewState = Review['review_state'];
export type ReviewInput = components['schemas']['ReviewInput'];
export type ReviewThread = components['schemas']['ReviewThread'];
export type ThreadAnchor = components['schemas']['ThreadAnchor'];

// Limits from api/openapi/admin.json.
export const REVIEW_NOTE_MAX = 2000;
export const COMMENT_MAX = 5000;

const json = (method: string, body?: unknown): RequestInit => ({
  method,
  ...(body !== undefined && { body: JSON.stringify(body) }),
});

export function submitReview(id: string, input: ReviewInput) {
  return api<{ data: Review }>(`/entries/${id}/review`, json('POST', input)).then((r) => r.data);
}

export function withdrawReview(id: string) {
  return api<{ data: Review }>(`/entries/${id}/review`, json('DELETE')).then((r) => r.data);
}

// The API answers 409 when expectedVersion is not the entry's current version.
// expectedTermsVersion goes only when the entry detail carries one (#364).
export function approveReview(id: string, expectedVersion: number, expectedTermsVersion?: number) {
  return api<{ data: Review }>(
    `/entries/${id}/review/approve`,
    json('POST', {
      expected_version: expectedVersion,
      ...(expectedTermsVersion !== undefined && { expected_terms_version: expectedTermsVersion }),
    }),
  ).then((r) => r.data);
}

export function requestChanges(id: string, note: string) {
  return api<{ data: Review }>(`/entries/${id}/review/request-changes`, json('POST', { note })).then((r) => r.data);
}

// The API pages threads at 100 at most and sends no total, so the list reads
// the largest page and asks for one more thread to learn whether any were left
// out.
export const THREAD_PAGE = 100;

export type ThreadList = { items: ReviewThread[]; more: boolean };

export const threadsQuery = (id: string, fetcher: Fetcher = fetch) =>
  queryOptions({
    queryKey: entryKeys.threads(id),
    queryFn: async ({ signal }): Promise<ThreadList> => {
      const path = `/entries/${id}/review/threads`;
      const items = (await api<{ data: ReviewThread[] }>(`${path}?limit=${THREAD_PAGE}`, { signal }, fetcher)).data;
      if (items.length < THREAD_PAGE) return { items, more: false };
      const next = (await api<{ data: ReviewThread[] }>(`${path}?limit=1&offset=${THREAD_PAGE}`, { signal }, fetcher)).data;
      return { items, more: next.length > 0 };
    },
  });

export function openThread(id: string, anchor: ThreadAnchor, body: string) {
  return api<{ data: ReviewThread }>(`/entries/${id}/review/threads`, json('POST', { anchor, body })).then((r) => r.data);
}

export function replyToThread(id: string, threadId: string, body: string) {
  return api<{ data: ReviewThread }>(`/entries/${id}/review/threads/${threadId}/comments`, json('POST', { body })).then((r) => r.data);
}

export function setThreadResolved(id: string, threadId: string, resolved: boolean) {
  return api<{ data: ReviewThread }>(`/entries/${id}/review/threads/${threadId}/${resolved ? 'resolve' : 'reopen'}`, json('POST')).then(
    (r) => r.data,
  );
}
