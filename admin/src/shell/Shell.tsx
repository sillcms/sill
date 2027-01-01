import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useNavigate, useRouter, useRouterState } from '@tanstack/react-router';
import {
  Bell,
  CalendarDays,
  Plug,
  Wrench,
  Check,
  ChevronDown,
  MessageSquareText,
  ChevronRight,
  ChevronsUpDown,
  Columns3,
  ExternalLink,
  FileText,
  Forward,
  House,
  Image,
  KeyRound,
  Layers,
  Languages,
  LogOut,
  type LucideIcon,
  Menu as MenuIcon,
  Newspaper,
  PanelLeft,
  RotateCw,
  ScrollText,
  Settings,
  ShieldCheck,
  Tag,
  Users,
  UserRound,
} from 'lucide-react';
import { createContext, lazy, type ReactNode, Suspense, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useAdminEvents, useAdminEventsLive } from '../admin-events';
import { logout, type Profile } from '../api';
import { can } from '../capabilities';
import { leaveAfterSignOut } from '../auth';
import { type ContentModel, contentModelQuery } from '../content-model';
import { pendingCommentsQuery } from '../comments';
import { notificationKeys } from '../notifications';
import { entryQuery } from '../entries';
import { releaseQuery } from '../releases';
import {
  type AdminSite,
  activeItem,
  contentLanguage,
  countsQuery,
  crumbs,
  entryIdFromPath,
  markAllNotificationsRead,
  type NavGroup,
  type NavIcon,
  type NavItem,
  navGroups,
  navHref,
  notificationPollInterval,
  notificationsQuery,
  shellLanguage,
  siteQuery,
} from '../nav';
import { showToast } from '../toast';
import { Avatar } from '../ui/Avatar';
import { Button, IconButton } from '../ui/Button';
import { cx } from '../ui/cx';
import { Menu, MenuGroup, MenuItem, MenuRadioGroup, MenuRadioItem, MenuSeparator } from '../ui/Menu';
import { Popover, Tooltip } from '../ui/Overlay';
import { CommandPalette } from './CommandPalette';
import { PublishState } from './PublishState';
import { ImpersonationBanner } from './ImpersonationBanner';
import { shareBarHeight } from './bar-height';
import { ThemeSwitcher } from './ThemeSwitcher';
import { TwoStepBanner } from './TwoStepBanner';
import './shell.css';

const ICONS: Record<NavIcon, LucideIcon> = {
  home: House,
  board: Columns3,
  page: FileText,
  post: Newspaper,
  image: Image,
  menu: MenuIcon,
  tag: Tag,
  redirect: Forward,
  lang: Languages,
  users: Users,
  key: KeyRound,
  shield: ShieldCheck,
  audit: ScrollText,
  refresh: RotateCw,
  settings: Settings,
  calendar: CalendarDays,
  release: Layers,
  comment: MessageSquareText,
  integrations: Plug,
  tools: Wrench,
};

// Every Lucide icon by name, loaded only for a type whose icon is not above.
const LucideIconByName = lazy(() => import('./LucideIconByName'));

function ItemIcon({ item, className }: { item: NavItem; className?: string }) {
  const Icon = ICONS[item.icon];
  const known = <Icon size={16} className={className} aria-hidden />;
  if (!item.lucide) return known;
  return (
    <Suspense fallback={known}>
      <LucideIconByName name={item.lucide} fallback={known} {...(className && { className })} />
    </Suspense>
  );
}

const PHONE = '(max-width: 767px)';

function useStoredState(key: string, fallback: string): [string, (value: string) => void] {
  const [value, setValue] = useState(() => localStorage.getItem(key) ?? fallback);
  return [
    value,
    (next) => {
      localStorage.setItem(key, next);
      setValue(next);
    },
  ];
}

// Places in the top bar a screen can fill: lead opens the bar (the editor's
// phone header), crumb follows the breadcrumbs, status sits before the
// language menu and action after it.
export type SlotName = 'lead' | 'crumb' | 'status' | 'action';
type Slots = Partial<Record<SlotName, HTMLElement | null>>;
// Exported so a screen test can supply the places the bar would.
export const SlotContext = createContext<Slots>({});
// Exported so a screen test can supply the language the shell would.
export const ContentLanguage = createContext<string | undefined>(undefined);

export function PageSlot({ name, children }: { name: SlotName; children: ReactNode }) {
  const slot = useContext(SlotContext)[name];
  return slot ? createPortal(children, slot) : null;
}

// The language the top bar set for content; undefined until the site's
// languages have loaded.
export function useContentLanguage(): string | undefined {
  return useContext(ContentLanguage);
}

// A screen renders its primary action through this, and the top bar shows it.
export function PageAction({ children }: { children: ReactNode }) {
  return <PageSlot name="action">{children}</PageSlot>;
}

// Fades a new screen in when the path changes; a filter, tab or page of the
// same screen changes only the search and gets no fade. It fades the page
// itself: a view transition shows a picture of the page while it runs, and
// every click until it ends is lost.
function useScreenFade() {
  const page = useRef<HTMLElement>(null);
  // The path on screen, not the one asked for, which changes before its loader is done.
  const path = useRouterState({ select: (s) => s.matches.at(-1)?.pathname });
  const shown = useRef(path);
  useLayoutEffect(() => {
    if (shown.current === path) return;
    shown.current = path;
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    // A screen with a section menu of its own keeps that menu still.
    const body = page.current?.querySelector('[data-screen-body]') ?? page.current;
    body?.animate({ opacity: [0, 1] }, { duration: 200, easing: 'ease-out' });
  }, [path]);
  return page;
}

export function Shell({ user, children }: { user: Profile; children: ReactNode }) {
  useAdminEvents();
  const [sidebar, setSidebar] = useStoredState('sill.sidebar', 'full');
  const [storedLang, setLang] = useStoredState('sill.lang', '');
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [actionSlot, setActionSlot] = useState<HTMLElement | null>(null);
  const [leadSlot, setLeadSlot] = useState<HTMLElement | null>(null);
  const [crumbSlot, setCrumbSlot] = useState<HTMLElement | null>(null);
  const [statusSlot, setStatusSlot] = useState<HTMLElement | null>(null);
  const site = useQuery(siteQuery);
  const requestedLang = contentLanguage(storedLang, site.data);
  const counts = useQuery({ ...countsQuery(requestedLang), enabled: !site.isPending });
  const lang = shellLanguage(storedLang, site.data, counts.data?.lang);
  const location = useRouterState({ select: (s) => s.location });
  const page = useScreenFade();
  const model = useQuery(contentModelQuery);
  const pendingComments = useQuery({ ...pendingCommentsQuery, enabled: can(user, 'comments:moderate') });
  const groups = navGroups(user, counts.data, model.data, pendingComments.data);
  const entryId = entryIdFromPath(location.pathname);
  // Disabled: the editor route's loader fetches the entry; this only reads it.
  const entry = useQuery({ ...entryQuery(entryId ?? ''), enabled: false });
  const releaseId = /^\/releases\/([^/]+)$/.exec(location.pathname)?.[1];
  const release = useQuery({ ...releaseQuery(releaseId ?? ''), enabled: false });
  const type = entryId ? entry.data?.type : location.search.type;
  const slots = useMemo(
    () => ({ lead: leadSlot, crumb: crumbSlot, status: statusSlot, action: actionSlot }),
    [leadSlot, crumbSlot, statusSlot, actionSlot],
  );

  useEffect(() => {
    setDrawerOpen(false);
  }, [location.pathname, location.searchStr]);

  function toggleSidebar() {
    if (window.matchMedia(PHONE).matches) setDrawerOpen(true);
    else setSidebar(sidebar === 'slim' ? 'full' : 'slim');
  }

  return (
    <SlotContext.Provider value={slots}>
      <ContentLanguage.Provider value={lang}>
        <div className="shell">
          <Sidebar groups={groups} user={user} slim={sidebar === 'slim'} pathname={location.pathname} type={type} />
          <BaseDialog.Root open={drawerOpen} onOpenChange={(open: boolean) => setDrawerOpen(open)}>
            <BaseDialog.Portal>
              <BaseDialog.Backdrop className="ui-scrim shell-drawer-scrim" />
              <BaseDialog.Popup className="shell-drawer" aria-label="Admin menu">
                <Sidebar groups={groups} user={user} slim={false} pathname={location.pathname} type={type} />
              </BaseDialog.Popup>
            </BaseDialog.Portal>
          </BaseDialog.Root>
          <div className="shell-main">
            {user.impersonation ? (
              <ImpersonationBanner impersonation={user.impersonation} />
            ) : (
              user.two_factor_deadline && <TwoStepBanner deadline={user.two_factor_deadline} />
            )}
            <header className="shell-top" ref={shareBarHeight}>
              <IconButton
                label={sidebar === 'slim' ? 'Expand sidebar' : 'Collapse sidebar'}
                className="shell-toggle"
                onClick={toggleSidebar}
              >
                <PanelLeft size={16} aria-hidden />
              </IconButton>
              <IconButton label="Open menu" className="shell-menu" onClick={toggleSidebar}>
                <MenuIcon size={20} aria-hidden />
              </IconButton>
              <div className="shell-lead" ref={setLeadSlot} />
              <Breadcrumbs
                groups={groups}
                pathname={location.pathname}
                type={type}
                here={entryId ? entry.data?.title : releaseId ? release.data?.name : undefined}
                model={model.data}
                slot={setCrumbSlot}
              />
              <div className="shell-tools">
                <CommandPalette groups={groups} lang={lang} />
                <ThemeSwitcher />
                <PublishState user={user} />
                <Notifications />
                <div className="shell-status" ref={setStatusSlot} />
                <LanguageMenu value={lang ?? ''} languages={site.data?.languages} onChange={setLang} />
                <div className="shell-action" ref={setActionSlot} />
              </div>
              <RouteProgress />
            </header>
            <main ref={page} className="shell-page">{children}</main>
          </div>
        </div>
      </ContentLanguage.Provider>
    </SlotContext.Provider>
  );
}

function Sidebar({
  groups,
  user,
  slim,
  pathname,
  type,
}: {
  groups: NavGroup[];
  user: Profile;
  slim: boolean;
  pathname: string;
  type: unknown;
}) {
  const current = activeItem(groups, pathname, type);
  return (
    <nav aria-label="Admin" className={cx('shell-side', slim && 'shell-side-slim')}>
      <div className="shell-brand">
        {slim ? (
          <span className="sill-mark sill-icon shell-icon" role="img" aria-label="Sill" />
        ) : (
          <span className="sill-mark sill-wordmark shell-word" role="img" aria-label="Sill" />
        )}
      </div>
      {groups.map((group) => (
        <div key={group.label} className="shell-ngrp" role="group" aria-label={group.label}>
          <div className="shell-nh" aria-hidden>
            {group.label}
          </div>
          {group.items.map((item) => {
            const link = (
              <Link
                to={item.to}
                {...(item.type && { search: { type: item.type } })}
                className={cx('shell-ni', item === current && 'shell-ni-on')}
                aria-current={item === current ? 'page' : undefined}
                aria-label={slim ? item.label : undefined}
                activeOptions={{ exact: true }}
              >
                <ItemIcon item={item} className="shell-ic" />
                <span className="shell-ni-l">{item.label}</span>
                {item.count !== undefined && <span className="shell-cnt">{item.count}</span>}
              </Link>
            );
            return slim ? (
              <Tooltip key={item.id} content={item.label} side="right">
                {link}
              </Tooltip>
            ) : (
              <span key={item.id} className="shell-ni-w">
                {link}
              </span>
            );
          })}
        </div>
      ))}
      <AccountMenu user={user} slim={slim} />
    </nav>
  );
}

function useSite() {
  const { data: site } = useQuery(siteQuery);
  return { site, name: site?.name || 'Site' };
}

function AccountMenu({ user, slim }: { user: Profile; slim: boolean }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { name: site } = useSite();
  // Leave only once the server has ended the session, and leave before
  // clearing, so the mounted shell cannot refetch into the emptied cache.
  const signOut = useMutation({
    mutationFn: logout,
    meta: { errorToast: false },
    onSuccess: () => leaveAfterSignOut((opts) => navigate(opts), () => queryClient.clear()),
    onError: () => showToast('Could not sign out. Try again.', { label: 'Retry', onClick: () => signOut.mutate() }),
  });
  return (
    <Menu
      label="Account"
      trigger={
        <button type="button" className="shell-me" aria-label={`Account: ${user.name}`}>
          <Avatar name={user.display_name || user.name} {...(user.avatar_url ? { src: user.avatar_url } : {})} size="lg" />
          {!slim && (
            <>
              <span className="shell-me-t">
                <span className="shell-me-n"><bdi>{user.display_name || user.name}</bdi></span>
                <span className="shell-me-s">
                  {user.role === 'administrator' ? 'Admin' : (user.role_name ?? user.role)} · {site}
                </span>
              </span>
              <ChevronsUpDown size={14} className="shell-ic" aria-hidden />
            </>
          )}
        </button>
      }
    >
      <MenuGroup label={user.email}>
        <MenuItem icon={<UserRound size={16} aria-hidden />} onClick={() => void navigate({ to: '/account' })}>Your profile</MenuItem>
        <MenuItem icon={<Bell size={16} aria-hidden />} onClick={() => void navigate({ to: '/notifications' })}>Notifications</MenuItem>
        <MenuItem icon={<ShieldCheck size={16} aria-hidden />} onClick={() => void navigate({ to: '/account/security' })}>
          Account security
        </MenuItem>
        <MenuItem icon={<LogOut size={16} aria-hidden />} onClick={() => signOut.mutate()} disabled={signOut.isPending}>
          Sign out
        </MenuItem>
      </MenuGroup>
    </Menu>
  );
}

function SiteSwitcher() {
  const { site, name } = useSite();
  return (
    <Menu
      label="Sites"
      trigger={
        <button type="button" className="shell-site" aria-label={`Site: ${name}, switch site`}>
          <span className="shell-fav" aria-hidden>
            {name.charAt(0).toUpperCase()}
          </span>
          <span className="shell-site-n">{name}</span>
          <ChevronsUpDown size={14} className="shell-ic" aria-hidden />
        </button>
      }
    >
      <MenuGroup label="Sites">
        <MenuItem icon={<Check size={16} aria-hidden />}>{name}</MenuItem>
      </MenuGroup>
      {site?.site_url && (
        <>
          <MenuSeparator />
          <MenuItem
            icon={<ExternalLink size={16} aria-hidden />}
            onClick={() => window.open(site.site_url, '_blank', 'noopener')}
          >
            Visit site
          </MenuItem>
        </>
      )}
    </Menu>
  );
}

function Breadcrumbs({
  groups,
  pathname,
  type,
  here,
  model,
  slot,
}: {
  groups: NavGroup[];
  pathname: string;
  type: unknown;
  here: string | undefined;
  model: ContentModel | undefined;
  slot: (el: HTMLElement | null) => void;
}) {
  const router = useRouter();
  const trail = crumbs(groups, pathname, type, here, model);
  const last = trail[trail.length - 1];
  return (
    <>
      <nav aria-label="Breadcrumb" className="shell-crumb">
        <SiteSwitcher />
        {trail.map((c, index) => (
          <span key={c.label} className="shell-crumb-i">
            <ChevronRight size={14} className="shell-sep" aria-hidden />
            {index === 0 ? (
              <Menu
                label="Switch section"
                trigger={
                  <Button size="sm" variant="ghost" className="shell-section" aria-label={`Section: ${c.label}, switch section`}>
                    {c.label}<ChevronDown size={14} aria-hidden />
                  </Button>
                }
              >
                {groups.map((group) => (
                  <MenuGroup key={group.label} label={group.label}>
                    {group.items.map((item) => (
                      <MenuItem
                        key={item.id}
                        icon={<ItemIcon item={item} />}
                        meta={activeItem(groups, pathname, type) === item ? <Check size={14} aria-label="Current section" /> : item.count}
                        onClick={() => router.history.push(navHref(item))}
                      >
                        {item.label}
                      </MenuItem>
                    ))}
                  </MenuGroup>
                ))}
              </Menu>
            ) : c.to ? (
              <a
                href={c.to}
                onClick={(e) => {
                  e.preventDefault();
                  router.history.push(`${e.currentTarget.pathname}${e.currentTarget.search}`);
                }}
              >
                {c.label}
              </a>
            ) : (
              <span className="shell-here" aria-current="page">
                {c.label}
              </span>
            )}
          </span>
        ))}
        <span className="shell-crumb-slot" ref={slot} />
      </nav>
      <span className="shell-title">{last?.label}</span>
    </>
  );
}

function Notifications() {
  const router = useRouter();
  const queryClient = useQueryClient();
  // While the event stream is live the server pushes notifications; the poll
  // is only the disconnected fallback.
  const sseLive = useAdminEventsLive();
  const { data, isPending, isError, refetch } = useQuery({ ...notificationsQuery, refetchInterval: sseLive ? false : notificationPollInterval });
  const [open, setOpen] = useState(false);
  const unread = data?.unread_count ?? 0;
  const markRead = useMutation({
    mutationFn: markAllNotificationsRead,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: notificationKeys.all }),
  });
  return (
    <Popover
      label="Notifications"
      open={open}
      onOpenChange={setOpen}
      trigger={
        <IconButton label={unread > 0 ? `Notifications, ${unread} unread` : 'Notifications'} className="shell-bell">
          <Bell size={16} aria-hidden />
          {unread > 0 && <span className="shell-pip" aria-hidden />}
        </IconButton>
      }
    >
      <div className="shell-nt">
        <div className="shell-nt-h">
          <span>Notifications</span>
          {unread > 0 && (
            <Button size="sm" variant="ghost" onClick={() => markRead.mutate()} busy={markRead.isPending}>
              Mark all read
            </Button>
          )}
        </div>
        {isPending && <p className="shell-nt-empty" role="status">Loading notifications…</p>}
        {isError && <div className="shell-nt-empty" role="alert"><p>Could not load notifications.</p><Button size="sm" onClick={() => void refetch()}>Try again</Button></div>}
        {data && data.items.length === 0 && <p className="shell-nt-empty">Nothing new.</p>}
        {data?.items.map((n) => (
          <button
            key={n.id}
            type="button"
            className={cx('shell-nt-i', n.read_at === null && 'shell-nt-unread')}
            onClick={() => {
              setOpen(false);
              if (n.link.startsWith('/') && !n.link.startsWith('//')) router.history.push(n.link);
            }}
          >
            <span className="shell-nt-t">
              {n.read_at === null && <span className="visually-hidden">Unread: </span>}
              {n.title}
            </span>
            {n.body && <span className="shell-nt-b">{n.body}</span>}
          </button>
        ))}
        <Link className="shell-nt-all" to="/notifications" onClick={() => setOpen(false)}>View all notifications</Link>
      </div>
    </Popover>
  );
}

function LanguageMenu({
  value,
  languages,
  onChange,
}: {
  value: string;
  languages: AdminSite['languages'] | undefined;
  onChange: (lang: string) => void;
}) {
  if (!value) return null;
  const codes = languages?.length ? languages.map((l) => l.code) : [value];
  return (
    <Menu
      label="Language"
      trigger={
        <Button size="sm" className="shell-lang" aria-label={`Language: ${value.toUpperCase()}, change`}>
          <Languages size={14} aria-hidden />
          {value.toUpperCase()}
          <ChevronDown size={14} className="shell-ic" aria-hidden />
        </Button>
      }
    >
      <MenuRadioGroup value={value} onValueChange={onChange} label="Content language">
        {codes.map((code) => (
          <MenuRadioItem key={code} value={code} indicator="tick">
            {languages?.find((l) => l.code === code)?.name || code.toUpperCase()}
          </MenuRadioItem>
        ))}
      </MenuRadioGroup>
    </Menu>
  );
}

function RouteProgress() {
  const pending = useRouterState({ select: (s) => s.status === 'pending' });
  return pending ? (
    <span className="shell-progress" role="progressbar" aria-label="Loading page">
      <span />
    </span>
  ) : null;
}
