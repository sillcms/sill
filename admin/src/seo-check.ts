import { queryOptions } from '@tanstack/react-query';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import { api } from './api';

export type SeoCheckEntry = components['schemas']['SeoCheckEntry'];
export type SeoCheckCode = components['schemas']['SeoCheckFlag']['code'];
export type SeoCheckReport = operations['getSeoCheck']['responses'][200]['content']['application/json'];

export const SEO_CHECK_PAGE_SIZE = 25;

// Plain words for each flag. The wording follows the editor's SEO banner (Editor-SEO.dc.html).
export const seoCheckLabels: Record<SeoCheckCode, string> = {
  seo_title_missing: 'Search title missing',
  seo_title_long: 'Search title too long',
  seo_description_missing: 'Description missing',
  seo_description_long: 'Description too long',
  excerpt_missing: 'Excerpt missing',
  image_alt_missing: 'Image alt text missing',
  share_image_missing: 'Share image missing',
  not_in_sitemap: 'Hidden from search engines',
  not_in_llms_txt: 'Not in llms.txt',
  noindex_linked_from_menu: 'Hidden page linked from a menu',
  ai_usage_wider_than_site: 'Allows AI use the site reserves',
};

export const seoCheckCodes = [
  'seo_title_missing',
  'seo_title_long',
  'seo_description_missing',
  'seo_description_long',
  'excerpt_missing',
  'image_alt_missing',
  'share_image_missing',
  'not_in_sitemap',
  'not_in_llms_txt',
  'noindex_linked_from_menu',
  'ai_usage_wider_than_site',
] as const satisfies readonly SeoCheckCode[];

export type SeoCheckFilter = { flag: SeoCheckCode | undefined; page: number };

export const seoCheckKeys = {
  all: ['seo-check'] as const,
  list: (filter: SeoCheckFilter) => ['seo-check', 'list', filter] as const,
};

export function seoCheckPath({ flag, page }: SeoCheckFilter): string {
  const params = new URLSearchParams({ limit: String(SEO_CHECK_PAGE_SIZE), offset: String((page - 1) * SEO_CHECK_PAGE_SIZE) });
  if (flag) params.set('flag', flag);
  return `/seo-check?${params}`;
}

export const seoCheckQuery = (filter: SeoCheckFilter) =>
  queryOptions({
    queryKey: seoCheckKeys.list(filter),
    queryFn: ({ signal }) => api<SeoCheckReport>(seoCheckPath(filter), { signal }),
  });

export function entriesToFix(n: number): string {
  return n === 1 ? '1 entry to fix' : `${n} entries to fix`;
}

export function flagCount(summary: SeoCheckReport['summary'], code: SeoCheckCode): number {
  return summary[code] ?? 0;
}
