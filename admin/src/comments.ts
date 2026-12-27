import { queryOptions, type QueryClient } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type Comment = components['schemas']['Comment'];
export type CommentState = Comment['state'];
export type CommentListPage = { data: Comment[]; total: number };

export const COMMENT_STATES: readonly CommentState[] = ['pending', 'approved', 'spam', 'trash'];
export const COMMENT_PAGE_SIZE = 50;

export type CommentListFilters = {
  page: number;
  state: CommentState;
  lang?: string | undefined;
  entry?: string | undefined;
  email?: string | undefined;
};

export const commentKeys = {
  all: ['comments'] as const,
  lists: () => [...commentKeys.all, 'list'] as const,
  list: (filters: CommentListFilters) => [...commentKeys.lists(), filters] as const,
  details: () => [...commentKeys.all, 'detail'] as const,
  detail: (id: string) => [...commentKeys.details(), id] as const,
  pendingCount: () => [...commentKeys.all, 'pending-count'] as const,
  emailCounts: (email: string) => [...commentKeys.all, 'email-counts', email] as const,
};

export function commentListPath(filters: CommentListFilters, perPage = COMMENT_PAGE_SIZE): string {
  const q = new URLSearchParams({
    limit: String(perPage),
    offset: String((filters.page - 1) * perPage),
    state: filters.state,
  });
  if (filters.lang) q.set('lang', filters.lang);
  if (filters.entry) q.set('entry_id', filters.entry);
  if (filters.email) q.set('email', filters.email);
  return `/comments?${q}`;
}

export const commentListQuery = (filters: CommentListFilters) =>
  queryOptions({
    queryKey: commentKeys.list(filters),
    queryFn: ({ signal }) => api<CommentListPage>(commentListPath(filters), { signal }),
  });

export const commentQuery = (id: string) =>
  queryOptions({
    queryKey: commentKeys.detail(id),
    queryFn: async ({ signal }) => (await api<{ data: Comment }>(`/comments/${encodeURIComponent(id)}`, { signal })).data,
  });

// The sidebar needs only the total; asking for one row keeps the answer small.
export const pendingCommentsQuery = queryOptions({
  queryKey: commentKeys.pendingCount(),
  queryFn: async ({ signal }) =>
    (
      await api<CommentListPage>(commentListPath({ page: 1, state: 'pending' }, 1), { signal })
    ).total,
  staleTime: 30_000,
});

export function moderateComment(id: string, state: CommentState, version: number) {
  return api<{ data: Comment }>(`/comments/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify({ state, version }),
  }).then((answer) => answer.data);
}

export function moderateComments(items: readonly { id: string; version: number }[], state: CommentState) {
  return api<{ data: { changed: number } }>('/comments/bulk', {
    method: 'POST',
    body: JSON.stringify({ items, state }),
  }).then((answer) => answer.data);
}

export function deleteCommentsByEmail(email: string) {
  return api<{ data: { deleted: number } }>('/comments/delete-by-email', {
    method: 'POST',
    body: JSON.stringify({ email }),
  }).then((answer) => answer.data);
}

// The confirmation names what the address has in every state. Four one-row
// reads are enough because each answer carries the total the filter matches.
export const commentEmailCountsQuery = (email: string) =>
  queryOptions({
    queryKey: commentKeys.emailCounts(email),
    queryFn: ({ signal }) =>
      Promise.all(
        COMMENT_STATES.map(async (state) => ({
          state,
          total: (await api<CommentListPage>(commentListPath({ page: 1, state, email }, 1), { signal })).total,
        })),
      ),
  });

export async function invalidateCommentWrites(queryClient: QueryClient): Promise<void> {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: commentKeys.lists() }),
    queryClient.invalidateQueries({ queryKey: commentKeys.details() }),
    queryClient.invalidateQueries({ queryKey: commentKeys.pendingCount(), exact: true }),
    queryClient.invalidateQueries({ queryKey: [...commentKeys.all, 'email-counts'] }),
  ]);
}
