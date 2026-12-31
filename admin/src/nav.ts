import { type QueryClient, type QueryKey, queryOptions } from '@tanstack/react-query';
import type { components } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import { can, type HasCapabilities } from './capabilities';
import type { ContentModel, ContentType } from './content-model';
import { publishingAccess } from './deploys';
import { invalidatePublishState } from './publish-state-query';
import { entryKeys } from './entries';
import { settingsSections } from './settings-sections';
import { toolSections } from './tools';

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
  | 'audit'
  | 'refresh'
  | 'settings'
  | 'calendar'
  | 'release'
  | 'comment'
  | 'integrations'
  | 'tools';

export type NavItem = {
  id: string;
  label: string;
  icon: NavIcon;
  to:
    | '/'
    | '/board'
    | '/entries'
    | '/comments'
    | '/media'
    | '/menus'
    | '/terms'
    | '/redirects'
    | '/translations'
    | '/users'
    | '/tokens'
    | '/security'
    | '/publishing'
    | '/settings'
    | '/settings/languages'
    | '/settings/audit-log'
    | '/calendar'
    | '/releases'
    | '/integrations'
    | '/tools';
  // The content type a list of entries shows.
  type?: string;
  singular?: string;
  // The Lucide name of a declared type's icon, when it is none of the above.
  lucide?: string;
  count?: number | undefined;
};

export type NavGroup = { label: string; items: NavItem[] };

export function navHref(item: Pick<NavItem, 'to' | 'type'>): string {
  return `${item.to}${item.type ? `?type=${item.type}` : ''}`;
}

const LUCIDE_ICONS: Record<string, NavIcon> = { 'file-text': 'page', newspaper: 'post' };

// Pages and posts keep their place and their counts, and the other declared
// types follow in the order of the code. Until the model has loaded, and when
// it cannot be, the sidebar lists those two.
function typeItems(types: readonly ContentType[] | undefined, counts: ShellCounts | undefined): NavItem[] {
  const pages = { id: 'pages', label: 'Pages', icon: 'page', to: '/entries', type: 'page', count: counts?.pages } as const;
  const posts = { id: 'posts', label: 'Posts', icon: 'post', to: '/entries', type: 'post', count: counts?.posts } as const;
  if (!types) return [pages, posts];
  const item = (t: ContentType): NavItem => {
    const known = LUCIDE_ICONS[t.icon];
    return {
      id: `type-${t.key}`,
      to: '/entries',
      type: t.key,
      ...[pages, posts].find((i) => i.type === t.key),
      label: t.label,
      singular: t.singular,
      icon: known ?? 'page',
      ...(!known && { lucide: t.icon }),
    };
  };
  const place = (t: ContentType) => (t.key === 'page' ? 0 : t.key === 'post' ? 1 : 2);
  return [...types].sort((a, b) => place(a) - place(b)).map(item);
}

// The name of the terms screen, in the sidebar and as its title.
export function termsLabel(model: Pick<ContentModel, 'taxonomies'> | undefined): string {
  return model?.taxonomies?.length ? 'Taxonomies' : 'Categories and tags';
}

// Only screens that exist are listed; the boards' other items arrive with their screens.
export function navGroups(who: HasCapabilities, counts: ShellCounts | undefined, model?: ContentModel, pendingComments?: number): NavGroup[] {
  const groups: Array<{ label: string; items: Array<NavItem & { show?: boolean }> }> = [
    {
      label: 'Content',
      items: [
        { id: 'home', label: 'Home', icon: 'home', to: '/' },
        { id: 'board', label: 'Board', icon: 'board', to: '/board' },
        { id: 'calendar', label: 'Calendar', icon: 'calendar', to: '/calendar' },
        { id: 'releases', label: 'Releases', icon: 'release', to: '/releases' },
        ...typeItems(model?.types, counts),
        { id: 'comments', label: 'Comments', icon: 'comment', to: '/comments', show: can(who, 'comments:moderate'), count: pendingComments },
        { id: 'media', label: 'Media', icon: 'image', to: '/media', show: can(who, 'media:upload') },
      ],
    },
    {
      label: 'Site',
      items: [
        { id: 'menus', label: 'Menus', icon: 'menu', to: '/menus', show: can(who, 'menus:manage') },
        { id: 'terms', label: termsLabel(model), icon: 'tag', to: '/terms', show: can(who, 'terms:manage') },
        { id: 'redirects', label: 'Redirects', icon: 'redirect', to: '/redirects', show: can(who, 'redirects:manage') },
        { id: 'translations', label: 'Translations', icon: 'lang', to: '/translations', show: can(who, 'entries:edit_any') },
      ],
    },
    {
      label: 'Settings',
      items: [
        { id: 'settings', label: 'Settings', icon: 'settings', to: '/settings', show: can(who, 'settings:manage') },
        { id: 'languages', label: 'Languages', icon: 'lang', to: '/settings/languages', show: can(who, 'settings:manage') },
        { id: 'users', label: 'Users', icon: 'users', to: '/users', show: can(who, 'users:manage') },
        { id: 'tokens', label: 'API tokens', icon: 'key', to: '/tokens' },
        { id: 'security', label: 'Security', icon: 'shield', to: '/security', show: can(who, 'settings:manage') },
        { id: 'audit-log', label: 'Audit log', icon: 'audit', to: '/settings/audit-log', show: can(who, 'audit:read') },
        { id: 'integrations', label: 'Integrations', icon: 'integrations', to: '/integrations', show: can(who, 'integrations:read') },
        {
          id: 'publishing',
          label: 'Publishing',
          icon: 'refresh',
          to: '/publishing',
          show: publishingAccess(who).page,
        },
        { id: 'tools', label: 'Tools', icon: 'tools', to: '/tools', show: toolSections(who).length > 0 },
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

// The item for the current page: the content types share /entries and differ by ?type=.
export function activeItem(groups: readonly NavGroup[], pathname: string, type: unknown): NavItem | undefined {
  let best: NavItem | undefined;
  for (const item of groups.flatMap((g) => g.items)) {
    if (!under(pathname, item.to) || (item.type !== undefined && item.type !== type)) continue;
    if (!best || item.to.length > best.to.length) best = item;
  }
  return best;
}

const SECTION_LABELS: Record<string, string> = {
  entries: 'Entries',
  comments: 'Comments',
  media: 'Media',
  menus: 'Menus',
  redirects: 'Redirects',
  translations: 'Translations',
  users: 'Users',
  tokens: 'API tokens',
  security: 'Security',
  publishing: 'Publishing',
  settings: 'Settings',
  account: 'Your profile',
  notifications: 'Notifications',
  integrations: 'Integrations',
  tools: 'Tools',
  calendar: 'Calendar',
  releases: 'Releases',
};

export type Crumb = { label: string; to?: string };

const ACCOUNT_PAGES: Record<string, string> = {
  'sign-in': 'Password and sign-in',
  security: 'Account security',
  sessions: 'Sessions',
  'login-history': 'Login history',
};

// Breadcrumbs after the site: the section, then `here` (the entry's title in
// the editor) or "Edit" on a page below it.
export function crumbs(groups: readonly NavGroup[], pathname: string, type: unknown, here?: string, model?: ContentModel): Crumb[] {
  const item = activeItem(groups, pathname, type);
  const [section, ...rest] = pathname.split('/').filter(Boolean);
  if (section === undefined) return [{ label: 'Home' }];
  if (section === 'account' && rest.length > 0) {
    return [{ label: 'Your account', to: '/account' }, { label: ACCOUNT_PAGES[rest.join('/')] ?? 'Edit' }];
  }
  if (section === 'settings' && rest[0] === 'audit-log') return [{ label: 'Settings', to: '/settings' }, { label: 'Audit log' }];
  if (section === 'settings') {
    const page = settingsSections.find((item) => item.to === pathname.replace(/\/$/, ''));
    if (page) return [{ label: 'Settings', to: '/settings' }, { label: page.label }];
  }
  const label = item?.label ?? (section === 'terms' ? termsLabel(model) : SECTION_LABELS[section]) ?? section;
  if (rest.length === 0) return [{ label }];
  const to = item ? `${item.to}${item.type ? `?type=${item.type}` : ''}` : `/${section}`;
  if (section === 'entries' && rest[0] === 'new') return [{ label, to }, { label: item?.singular ? `New ${item.singular}` : 'New' }];
  if (section === 'entries' && rest[1] === 'review') {
    return [{ label, to }, { label: here || 'Edit', to: `/entries/${rest[0]}` }, { label: 'Review' }];
  }
  if (section === 'integrations') return [{ label, to }, { label: rest[0] === 'email' ? 'Email' : rest[0] === 'monitoring' ? 'Monitoring' : 'Webhooks' }];
  return [{ label, to }, { label: here || 'Edit' }];
}

// The entry editor and review URLs have no type, so the shell reads it from the loaded entry.
export function entryIdFromPath(pathname: string): string | undefined {
  return /^\/entries\/(?!new$)([^/]+)(?:\/review)?$/.exec(pathname)?.[1];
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
  invalidatePublishState(queryClient);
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

// The notification bell's fallback cadence while the admin event stream is
// down; the shell disables the poll while SSE is connected.
export const notificationPollInterval = 5 * 60_000;

export const notificationsQuery = queryOptions({
  queryKey: shellKeys.notifications,
  queryFn: async ({ signal }) => (await api<{ data: NotificationPage }>('/notifications?limit=8', { signal })).data,
  staleTime: 60_000,
  refetchInterval: notificationPollInterval,
});

export function markAllNotificationsRead() {
  return api<{ data: { unread_count: number } }>('/notifications', {
    method: 'PATCH',
    body: JSON.stringify({ all: true }),
  });
}
