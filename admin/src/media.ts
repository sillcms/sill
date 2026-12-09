import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, ApiError, type Fetcher } from './api';

export type Media = components['schemas']['Media'];
type SignedUpload = components['schemas']['SignedUpload'];

export const MEDIA_PAGE_SIZE = 50;
export const MEDIA_ACCEPT = 'image/jpeg,image/png,image/gif,image/webp,image/avif,application/pdf';

export type MediaFilters = { page: number; q?: string | undefined };

export const mediaKeys = {
  all: ['media'] as const,
  lists: () => [...mediaKeys.all, 'list'] as const,
  list: (filters: MediaFilters) => [...mediaKeys.lists(), filters] as const,
};

export const mediaListQuery = (filters: MediaFilters, fetcher: Fetcher = fetch) =>
  queryOptions({
    queryKey: mediaKeys.list(filters),
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ limit: String(MEDIA_PAGE_SIZE), offset: String((filters.page - 1) * MEDIA_PAGE_SIZE) });
      if (filters.q) q.set('q', filters.q);
      return (await api<{ data: Media[] }>(`/media?${q}`, { signal }, fetcher)).data;
    },
  });

// With S3 storage the browser sends the bytes straight to the bucket; local
// storage answers the grant request with 501 and takes a multipart upload.
export async function uploadMedia(file: File, fetcher: Fetcher = fetch): Promise<Media> {
  let grant: SignedUpload;
  try {
    grant = await api<SignedUpload>(
      '/media/uploads',
      { method: 'POST', body: JSON.stringify({ filename: file.name, content_type: file.type, size: file.size }) },
      fetcher,
    );
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 501)) throw err;
    const form = new FormData();
    form.append('file', file);
    return (await api<{ data: Media }>('/media', { method: 'POST', body: form }, fetcher)).data;
  }
  const put = await fetcher(grant.upload_url, { method: grant.method, headers: grant.headers, body: file });
  if (!put.ok) throw new ApiError(put.status, 'The file could not be sent to storage. Please try again.');
  return (await api<{ data: Media }>(`/media/uploads/${grant.id}/complete`, { method: 'POST' }, fetcher)).data;
}

export function updateAlt(id: string, alt: string, fetcher: Fetcher = fetch) {
  return api<{ data: Media }>(`/media/${id}`, { method: 'PATCH', body: JSON.stringify({ alt }) }, fetcher).then((r) => r.data);
}
