import { type QueryClient, type QueryKey, queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { can } from './capabilities';
import { entryKeys } from './entries';

export type ShellCounts = components['schemas']['AdminShellCounts'];
export type NotificationPage = components['schemas']['NotificationPage'];
export type AdminSite = components['schemas']['AdminSite'];

export type NavIcon =
  | 'home'
  | 'board'
  | 'page'
  | 'post'
  | 'image'
  | 'menu'
  | 'tag'
  | 'redirect'
  | 'lang'
  | 'users'
  | 'key'
  | 'shield'
  | 'refresh'
  | 'settings';

export type NavItem = {
  id: string;
  label: string;
  icon: NavIcon;
  to:
    | '/'
    | '/board'
    | '/entries'
    | '/media'
    | '/menus'
    | '/terms'
    | '/redirects'
    | '/translations'
    | '/users'
    | '/tokens'
    | '/security'
    | '/cache'
    | '/settings'
    | '/settings/languages';
  type?: 'page' | 'post';
  count?: number | undefined;
};

export type NavGroup = { label: string; items: NavItem[] };

// Only screens that exist are listed; the boards' other items arrive with their screens.
export function navGroups(role: string, counts: ShellCounts | undefined): NavGroup[] {
  const groups: Array<{ label: string; items: Array<NavItem & { show?: boolean }> }> = [
    {
      label: 'Content',
      items: [
        { id: 'home', label: 'Home', icon: 'home', to: '/' },
        { id: 'board', label: 'Board', icon: 'board', to: '/board' },
        { id: 'pages', label: 'Pages', icon: 'page', to: '/entries', type: 'page', count: counts?.pages },
        { id: 'posts', label: 'Posts', icon: 'post', to: '/entries', type: 'post', count: counts?.posts },
        { id: 'media', label: 'Media', icon: 'image', to: '/media', show: can(role, 'media:upload') },
      ],
    },
    {
      label: 'Site',
      items: [
        { id: 'menus', label: 'Menus', icon: 'menu', to: '/menus', show: can(role, 'menus:manage') },
        { id: 'terms', label: 'Categories and tags', icon: 'tag', to: '/terms', show: can(role, 'terms:manage') },
        { id: 'redirects', label: 'Redirects', icon: 'redirect', to: '/redirects', show: can(role, 'redirects:manage') },
        { id: 'translations', label: 'Translations', icon: 'lang', to: '/translations', show: can(role, 'entries:edit_any') },
      ],
    },
    {
      label: 'Settings',
      items: [
        { id: 'settings', label: 'Settings', icon: 'settings', to: '/settings', show: can(role, 'settings:manage') },
        { id: 'languages', label: 'Languages', icon: 'lang', to: '/settings/languages', show: can(role, 'settings:manage') },
        { id: 'users', label: 'Users', icon: 'users', to: '/users', show: can(role, 'users:manage') },
        { id: 'tokens', label: 'API tokens', icon: 'key', to: '/tokens' },
        { id: 'security', label: 'Security', icon: 'shield', to: '/security', show: can(role, 'settings:manage') },
        { id: 'cache', label: 'Cache', icon: 'refresh', to: '/cache', show: can(role, 'settings:manage') },
      ],
    },
  ];
  return groups
    .map((g) => ({ label: g.label, items: g.items.filter((i) => i.show !== false).map(({ show: _, ...item }) => item) }))
    .filter((g) => g.items.length > 0);
}

function under(pathname: string, to: string): boolean {
  return to === '/' ? pathname === '/' : pathname === to || pathname.startsWith(`${to}/`);
}

// The item for the current page: Pages and Posts share /entries and differ by ?type=.
export function activeItem(groups: readonly NavGroup[], pathname: string, type: unknown): NavItem | undefined {
  let best: NavItem | undefined;
  for (const item of groups.flatMap((g) => g.items)) {
    if (!under(pathname, item.to) || (item.type !== undefined && item.type !== type)) continue;
    if (!best || item.to.length > best.to.length) best = item;
  }
  return best;
}

const PATH_LABELS: Record<string, string> = {
  'settings/languages': 'Languages',
  'account/security': 'Account security',
};

const SECTION_LABELS: Record<string, string> = {
  entries: 'Entries',
  media: 'Media',
  menus: 'Menus',
  terms: 'Categories and tags',
  redirects: 'Redirects',
  translations: 'Translations',
  users: 'Users',
  tokens: 'API tokens',
  security: 'Security',
  cache: 'Cache',
  settings: 'Settings',
};

export type Crumb = { label: string; to?: string };

// Breadcrumbs after the site: the section, then `here` (the entry's title in
// the editor) or "Edit" on a page below it.
export function crumbs(groups: readonly NavGroup[], pathname: string, type: unknown, here?: string): Crumb[] {
  const item = activeItem(groups, pathname, type);
  const [section, ...rest] = pathname.split('/').filter(Boolean);
  if (section === undefined) return [{ label: 'Home' }];
  const pathLabel = PATH_LABELS[[section, ...rest].join('/')];
  if (pathLabel) return [{ label: pathLabel }];
  const label = item?.label ?? SECTION_LABELS[section] ?? section;
  if (rest.length === 0) return [{ label }];
  const to = item ? `${item.to}${item.type ? `?type=${item.type}` : ''}` : `/${section}`;
  if (section === 'entries' && rest[1] === 'review') {
    return [{ label, to }, { label: here || 'Edit', to: `/entries/${rest[0]}` }, { label: 'Review' }];
  }
  return [{ label, to }, { label: here || 'Edit' }];
}

// The entry editor and review URLs have no type, so the shell reads it from the loaded entry.
export function entryIdFromPath(pathname: string): string | undefined {
  return /^\/entries\/([^/]+)(?:\/review)?$/.exec(pathname)?.[1];
}

export const shellKeys = {
  site: ['shell', 'site'] as const,
  countsAll: () => ['shell', 'counts'] as const,
  counts: (lang: string | undefined) => [...shellKeys.countsAll(), { lang }] as const,
  notifications: ['notifications', 'list', { limit: 8 }] as const,
};

// The sidebar counts are entry counts keyed by language, so an entry write
// invalidates their whole prefix with the entry queries the write affects.
export function invalidateEntryWrites(queryClient: QueryClient, entries: QueryKey = entryKeys.lists()) {
  void queryClient.invalidateQueries({ queryKey: entries });
  void queryClient.invalidateQueries({ queryKey: shellKeys.countsAll() });
}

export const siteQuery = queryOptions({
  queryKey: shellKeys.site,
  queryFn: async ({ signal }) => (await api<{ data: AdminSite }>('/site', { signal })).data,
  staleTime: 5 * 60_000,
});

// A stored language is used only while the site still has it enabled.
export function contentLanguage(stored: string, site: AdminSite | undefined): string | undefined {
  return site?.languages.some((l) => l.code === stored) ? stored : undefined;
}

export function shellLanguage(
  stored: string,
  site: AdminSite | undefined,
  countsLang: string | undefined,
): string | undefined {
  return contentLanguage(stored, site) ?? countsLang ?? site?.languages[0]?.code;
}

export const countsQuery = (lang: string | undefined) =>
  queryOptions({
    queryKey: shellKeys.counts(lang),
    queryFn: async ({ signal }) =>
      (await api<{ data: ShellCounts }>(`/counts${lang ? `?lang=${encodeURIComponent(lang)}` : ''}`, { signal })).data,
    staleTime: 60_000,
  });

export const notificationsQuery = queryOptions({
  queryKey: shellKeys.notifications,
  queryFn: async ({ signal }) => (await api<{ data: NotificationPage }>('/notifications?limit=8', { signal })).data,
  staleTime: 60_000,
  refetchInterval: 5 * 60_000,
});

export function markAllNotificationsRead() {
  return api<{ data: { unread_count: number } }>('/notifications', {
    method: 'PATCH',
    body: JSON.stringify({ all: true }),
  });
}
