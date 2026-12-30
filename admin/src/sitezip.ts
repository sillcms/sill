import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api, type Fetcher } from './api';
import { formatDateTime } from './format';
import { relativeTime } from './entry-list';

export type SiteZipState = components['schemas']['SiteZipState'];

export const siteZipKeys = {
  all: ['site-zip'] as const,
  status: () => [...siteZipKeys.all, 'status'] as const,
};

export const siteZipQuery = queryOptions({
  queryKey: siteZipKeys.status(),
  queryFn: async ({ signal }) => (await api<{ data: SiteZipState }>('/site-zip', { signal })).data,
});

export function createSiteZip(fetcher?: Fetcher) {
  return api<{ data: SiteZipState }>('/site-zip', { method: 'POST' }, fetcher).then((r) => r.data);
}

export const siteZipDownloadURL = '/api/v1/admin/site-zip/download';

// The design names the address, not the whole URL: https adds nothing the
// administrator can change there.
export function siteZipAddress(siteURL: string): string {
  try {
    return new URL(siteURL).host || siteURL;
  } catch {
    return siteURL;
  }
}

export function siteZipMissingText(missing: readonly string[] | undefined): string {
  const names = new Set(missing ?? []);
  const parts: string[] = [];
  if (names.has('web_dir')) parts.push('the web directory');
  if (names.has('output_dir')) parts.push('the static output directory');
  if (parts.length === 0) return 'This server cannot build static files.';
  return `This server cannot build static files: ${parts.join(' and ')} ${parts.length === 1 ? 'is' : 'are'} missing.`;
}

export function siteZipMadeAt(createdAt: string, now: Date): string {
  const relative = relativeTime(createdAt, now);
  if (relative === 'Just now' || relative.endsWith(' ago') || relative === 'Yesterday') return relative.toLowerCase();
  return formatDateTime(createdAt);
}

export function siteZipFileCount(files: number | undefined): string {
  return `${files ?? 0} ${files === 1 ? 'file' : 'files'}`;
}
