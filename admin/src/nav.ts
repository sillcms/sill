import { queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { canManageRedirects } from './redirects';
import { canManageUsers } from './users';

export type ShellCounts = components['schemas']['AdminShellCounts'];
export type NotificationPage = components['schemas']['NotificationPage'];

export type NavIcon = 'home' | 'page' | 'post' | 'image' | 'menu' | 'tag' | 'redirect' | 'lang' | 'users' | 'key';

export type NavItem = {
  id: string;
  label: string;
  icon: NavIcon;
  to: '/' | '/entries' | '/media' | '/menus' | '/terms' | '/redirects' | '/translations' | '/users' | '/tokens';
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
        { id: 'pages', label: 'Pages', icon: 'page', to: '/entries', type: 'page', count: counts?.pages },
        { id: 'posts', label: 'Posts', icon: 'post', to: '/entries', type: 'post', count: counts?.posts },
        { id: 'media', label: 'Media', icon: 'image', to: '/media' },
      ],
    },
    {
      label: 'Site',
      items: [
        { id: 'menus', label: 'Menus', icon: 'menu', to: '/menus' },
        { id: 'terms', label: 'Categories and tags', icon: 'tag', to: '/terms' },
        { id: 'redirects', label: 'Redirects', icon: 'redirect', to: '/redirects', show: canManageRedirects(role) },
        { id: 'translations', label: 'Translations', icon: 'lang', to: '/translations' },
      ],
    },
    {
      label: 'Settings',
      items: [
        { id: 'users', label: 'Users', icon: 'users', to: '/users', show: canManageUsers(role) },
        { id: 'tokens', label: 'API tokens', icon: 'key', to: '/tokens' },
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
  const items = groups.flatMap((g) => g.items);
  return items.find((i) => under(pathname, i.to) && (i.type === undefined || i.type === type));
}

const SECTION_LABELS: Record<string, string> = {
  entries: 'Entries',
  media: 'Media',
  menus: 'Menus',
  terms: 'Categories and tags',
  redirects: 'Redirects',
  translations: 'Translations',
  users: 'Users',
  tokens: 'API tokens',
};

export type Crumb = { label: string; to?: string };

// Breadcrumbs after the site: the section, then "Edit" on a page below it.
export function crumbs(groups: readonly NavGroup[], pathname: string, type: unknown): Crumb[] {
  const item = activeItem(groups, pathname, type);
  const [section, ...rest] = pathname.split('/').filter(Boolean);
  if (section === undefined) return [{ label: 'Home' }];
  const label = item?.label ?? SECTION_LABELS[section] ?? section;
  if (rest.length === 0) return [{ label }];
  return [{ label, to: `/${section}` }, { label: 'Edit' }];
}

export const shellKeys = {
  counts: (lang: string | undefined) => ['shell', 'counts', { lang }] as const,
  notifications: ['notifications', 'list', { limit: 8 }] as const,
};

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
