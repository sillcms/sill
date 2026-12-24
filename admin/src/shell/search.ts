import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../../web/src/lib/api/admin-schema';
import { api } from '../api';
import { type ContentModel, typeLabel } from '../content-model';
import { type NavGroup, navHref } from '../nav';
import { settingDestination, settingsSections } from '../settings-sections';

export type ShellSearch = components['schemas']['AdminShellSearch'];
export type SearchItem = { id: string; label: string; detail: string; href: string; group: string; lang?: string; status?: string };

export const searchKeys = {
  results: (q: string, lang: string | undefined) => ['shell', 'search', { q, lang }] as const,
};

export function shellSearchQuery(q: string, lang: string | undefined) {
  return queryOptions({
    queryKey: searchKeys.results(q, lang),
    queryFn: async ({ signal }) => {
      const params = new URLSearchParams({ q, limit: '6' });
      if (lang) params.set('lang', lang);
      return (await api<{ data: ShellSearch }>(`/search?${params}`, { signal })).data;
    },
    staleTime: 30_000,
  });
}

export function searchItems(data: ShellSearch | undefined, groups: NavGroup[], query: string, model?: ContentModel): SearchItem[] {
  const navigation = groups.flatMap((group) => group.items);
  const sections = navigation.some((item) => item.to === '/settings')
    ? settingsSections.filter((section) => !navigation.some((item) => item.to === section.to)) : [];
  const term = query.trim().toLowerCase();
  return [
    ...(data?.entries.map((entry) => ({
      id: `entry:${entry.id}`, label: entry.title || entry.slug, detail: `${typeLabel(model, entry.type)} · /${entry.slug}`,
      href: `/entries/${encodeURIComponent(entry.id)}`, group: 'Entries', lang: entry.lang, status: entry.status,
    })) ?? []),
    ...(data?.media.map((file) => ({
      id: `media:${file.id}`, label: file.filename, detail: 'Open in media library',
      href: `/media?file=${encodeURIComponent(file.id)}`, group: 'Media',
    })) ?? []),
    ...(data?.settings.map((setting) => ({
      id: `setting:${setting.key}`, label: setting.label, detail: 'Open site settings', href: settingDestination(setting.key), group: 'Settings',
    })) ?? []),
    ...navigation.filter((item) => item.label.toLowerCase().includes(term))
      .map((item) => ({ id: `nav:${item.id}`, label: item.label, detail: 'Go to section', href: navHref(item), group: 'Navigation' })),
    ...sections.filter((section) => section.label.toLowerCase().includes(term))
      .map((section) => ({ id: `nav:settings-${section.id}`, label: section.label, detail: 'Go to settings section', href: section.to, group: 'Navigation' })),
  ];
}
