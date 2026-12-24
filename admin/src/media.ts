import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import { api, ApiError, storedIdSegment, type Fetcher, whileOwnedBy } from './api';
import { pageOwner } from './session-expiry';

export type Media = components['schemas']['Media'];
export type MediaDetail = components['schemas']['MediaDetail'];
export type MediaUse = components['schemas']['MediaUse'];
export type MediaFolder = components['schemas']['MediaFolder'];
export type MediaText = components['schemas']['MediaText'];
export type MediaUsage = operations['getMediaUsage']['responses'][200]['content']['application/json'];
export type MediaFolderPage = operations['listMediaFolders']['responses'][200]['content']['application/json'];
type SignedUpload = components['schemas']['SignedUpload'];
export type MediaPage = operations['listMedia']['responses'][200]['content']['application/json'];
export type MediaListItem = MediaPage['data'][number];

export const MEDIA_PAGE_SIZE = 50;
const FOLDER_PAGE_SIZE = 100;
export const MEDIA_ACCEPT = 'image/jpeg,image/png,image/gif,image/webp,image/avif,application/pdf';

export type MediaKind = 'image' | 'document';
// The library's orders besides the default, newest first.
export type MediaSort = 'oldest' | 'name' | 'size';
export type MediaFilters = {
  page: number;
  q?: string | undefined;
  type?: MediaKind | undefined;
  // Full types or families, as in a media field's allowed_mime_types.
  mime?: readonly string[] | undefined;
  missingAlt?: boolean | undefined;
  unused?: boolean | undefined;
  sort?: MediaSort | undefined;
  lang?: string | undefined;
  // A folder id lists that folder's files only; absent lists every folder.
  folderId?: string | undefined;
};

export const mediaKeys = {
  all: ['media'] as const,
  lists: () => [...mediaKeys.all, 'list'] as const,
  list: (filters: MediaFilters) => [...mediaKeys.lists(), filters] as const,
  detail: (id: string) => [...mediaKeys.all, 'detail', id] as const,
  chosen: (id: string) => [...mediaKeys.detail(id), 'chosen'] as const,
  usage: (id: string) => [...mediaKeys.all, 'usage', id] as const,
  text: (id: string, lang: string) => [...mediaKeys.all, 'text', id, lang] as const,
  folders: (parentId: string | null) => [...mediaKeys.all, 'folders', parentId] as const,
};

export function mediaListPath(filters: MediaFilters): string {
  const q = new URLSearchParams({ limit: String(MEDIA_PAGE_SIZE), offset: String((filters.page - 1) * MEDIA_PAGE_SIZE) });
  if (filters.q) q.set('q', filters.q);
  if (filters.type) q.set('type', filters.type);
  if (filters.mime?.length) q.set('mime', filters.mime.join(','));
  if (filters.missingAlt) q.set('missing_alt', 'true');
  if (filters.unused) q.set('unused', 'true');
  if (filters.sort) q.set('sort', filters.sort);
  if (filters.lang) q.set('lang', filters.lang);
  if (filters.folderId) q.set('folder_id', filters.folderId);
  return `/media?${q}`;
}

export const mediaListQuery = (filters: MediaFilters, fetcher: Fetcher = fetch) =>
  queryOptions({
    queryKey: mediaKeys.list(filters),
    queryFn: ({ signal }) => api<MediaPage>(mediaListPath(filters), { signal }, fetcher),
  });

// The same list read page after page, newest first, for a picker that keeps the pages it has.
export const mediaPagesQuery = (filters: Omit<MediaFilters, 'page' | 'sort'>, fetcher: Fetcher = fetch) =>
  infiniteQueryOptions({
    queryKey: [...mediaKeys.lists(), 'pages', filters] as const,
    queryFn: ({ signal, pageParam }) =>
      api<MediaPage>(`${mediaListPath({ ...filters, page: 1 })}${pageParam && `&cursor=${encodeURIComponent(pageParam)}`}`, { signal }, fetcher),
    initialPageParam: '',
    getNextPageParam: (last) => last.next_cursor,
  });

// mediaFoldersQuery lists every folder directly under parentId, or the
// top-level folders when parentId is null. The API caps a page at 100, so it
// reads pages until it has them all.
export const mediaFoldersQuery = (parentId: string | null, fetcher: Fetcher = fetch) =>
  queryOptions({
    queryKey: mediaKeys.folders(parentId),
    queryFn: async ({ signal }): Promise<MediaFolderPage> => {
      const data: MediaFolder[] = [];
      for (;;) {
        const params = new URLSearchParams({ limit: String(FOLDER_PAGE_SIZE), parent_id: parentId ?? 'root' });
        if (data.length > 0) params.set('offset', String(data.length));
        const page = await api<MediaFolderPage>(`/media/folders?${params}`, { signal }, fetcher);
        data.push(...page.data);
        if (page.data.length === 0 || data.length >= page.total) return { data, total: page.total };
      }
    },
  });

export const mediaDetailQuery = (id: string, fetcher: Fetcher = fetch) =>
  queryOptions({
    queryKey: mediaKeys.detail(id),
    queryFn: async ({ signal }) => (await api<{ data: MediaDetail }>(`/media/${storedIdSegment(id)}`, { signal }, fetcher)).data,
  });

// A file that content names, or null once it is deleted. Null is an answer: a
// refetch that fails later keeps it, and would keep the file if the 404 had been
// an error.
export const chosenMediaQuery = (id: string, fetcher: Fetcher = fetch) =>
  queryOptions({
    queryKey: mediaKeys.chosen(id),
    queryFn: async ({ signal }) => {
      try {
        return (await api<{ data: MediaDetail }>(`/media/${storedIdSegment(id)}`, { signal }, fetcher)).data;
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) return null;
        throw err;
      }
    },
  });

export const mediaUsageQuery = (id: string, fetcher: Fetcher = fetch) =>
  queryOptions({
    queryKey: mediaKeys.usage(id),
    queryFn: ({ signal }) => api<MediaUsage>(`/media/${id}/usage`, { signal }, fetcher),
  });

export const mediaTextQuery = (id: string, lang: string, fetcher: Fetcher = fetch) =>
  queryOptions({
    queryKey: mediaKeys.text(id, lang),
    queryFn: async ({ signal }) =>
      (await api<{ data: MediaText }>(`/media/${id}/translations/${encodeURIComponent(lang)}`, { signal }, fetcher)).data,
  });

// With S3 storage the browser sends the bytes straight to the bucket; local
// storage answers the grant request with 501 and takes a multipart upload.
export async function uploadMedia(file: File, fetcher: Fetcher = fetch): Promise<Media> {
  const owner = pageOwner.get();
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
  const put = await fetcher(grant.upload_url, { method: grant.method, headers: grant.headers, body: file }).finally(() => whileOwnedBy(owner));
  if (!put.ok) throw new ApiError(put.status, 'The file could not be sent to storage. Please try again.');
  return (await api<{ data: Media }>(`/media/uploads/${grant.id}/complete`, { method: 'POST' }, fetcher)).data;
}

export type FocalPoint = { x: number; y: number };

// null puts the focal point back at the centre.
export function setFocalPoint(id: string, point: FocalPoint | null, fetcher: Fetcher = fetch) {
  return api<{ data: Media }>(`/media/${id}`, { method: 'PATCH', body: JSON.stringify({ focal_point: point }) }, fetcher).then(
    (r) => r.data,
  );
}

// Saves alt text and caption in one language; the default language's text is
// the one kept on the file itself.
export function saveMediaText(id: string, lang: string, text: { alt: string; caption: string }, fetcher: Fetcher = fetch) {
  return api<{ data: MediaText }>(
    `/media/${id}/translations/${encodeURIComponent(lang)}`,
    { method: 'PUT', body: JSON.stringify(text) },
    fetcher,
  ).then((r) => r.data);
}

export function deleteMedia(id: string, fetcher: Fetcher = fetch) {
  return api<void>(`/media/${id}`, { method: 'DELETE' }, fetcher);
}

// Overwrites the file's bytes at its own address; the API refuses another type.
export async function replaceMediaFile(id: string, file: File, fetcher: Fetcher = fetch): Promise<Media> {
  const form = new FormData();
  form.append('file', file);
  return (await api<{ data: Media }>(`/media/${id}/file`, { method: 'PUT', body: form }, fetcher)).data;
}

// previewURL makes the browser fetch the file again after a replace, which
// keeps the address but changes sha256.
export function previewURL(item: Pick<Media, 'url' | 'sha256'>): string {
  return `${item.url}?v=${item.sha256}`;
}
