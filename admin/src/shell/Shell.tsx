import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useNavigate, useRouter, useRouterState } from '@tanstack/react-router';
import {
  Bell,
  Check,
  ChevronDown,
  ChevronRight,
  ChevronsUpDown,
  ExternalLink,
  FileText,
  Forward,
  House,
  Image,
  KeyRound,
  Languages,
  LogOut,
  type LucideIcon,
  Menu as MenuIcon,
  Newspaper,
  PanelLeft,
  Tag,
  Users,
} from 'lucide-react';
import { createContext, type ReactNode, useContext, useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { logout, type User } from '../api';
import { type SiteSettings, settingsQuery } from '../entries';
import { languagesQuery } from '../languages';
import {
  activeItem,
  countsQuery,
  crumbs,
  markAllNotificationsRead,
  type NavGroup,
  type NavIcon,
  navGroups,
  notificationsQuery,
  shellKeys,
} from '../nav';
import { Avatar } from '../ui/Avatar';
import { Button, IconButton } from '../ui/Button';
import { cx } from '../ui/cx';
import { Menu, MenuGroup, MenuItem, MenuRadioGroup, MenuRadioItem, MenuSeparator } from '../ui/Menu';
import { Popover, Tooltip } from '../ui/Overlay';
import './shell.css';

const ICONS: Record<NavIcon, LucideIcon> = {
  home: House,
  page: FileText,
  post: Newspaper,
  image: Image,
  menu: MenuIcon,
  tag: Tag,
  redirect: Forward,
  lang: Languages,
  users: Users,
  key: KeyRound,
};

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

const ActionSlot = createContext<HTMLElement | null>(null);

// A screen renders its primary action through this, and the top bar shows it.
export function PageAction({ children }: { children: ReactNode }) {
  const slot = useContext(ActionSlot);
  return slot ? createPortal(children, slot) : null;
}

export function Shell({ user, children }: { user: User; children: ReactNode }) {
  const [sidebar, setSidebar] = useStoredState('sill.sidebar', 'full');
  const [lang, setLang] = useStoredState('sill.lang', '');
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [actionSlot, setActionSlot] = useState<HTMLElement | null>(null);
  const counts = useQuery(countsQuery(lang || undefined));
  const location = useRouterState({ select: (s) => s.location });
  const groups = navGroups(user.role, counts.data);
  const type = location.search.type;

  useEffect(() => {
    setDrawerOpen(false);
  }, [location.pathname, location.searchStr]);

  function toggleSidebar() {
    if (window.matchMedia(PHONE).matches) setDrawerOpen(true);
    else setSidebar(sidebar === 'slim' ? 'full' : 'slim');
  }

  return (
    <ActionSlot.Provider value={actionSlot}>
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
          <header className="shell-top">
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
            <Breadcrumbs groups={groups} pathname={location.pathname} type={type} />
            <div className="shell-tools">
              <Notifications />
              <LanguageMenu value={lang || counts.data?.lang || ''} onChange={setLang} />
              <div className="shell-action" ref={setActionSlot} />
            </div>
            <RouteProgress />
          </header>
          <main className="shell-page">{children}</main>
        </div>
      </div>
    </ActionSlot.Provider>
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
  user: User;
  slim: boolean;
  pathname: string;
  type: unknown;
}) {
  const current = activeItem(groups, pathname, type);
  return (
    <nav aria-label="Admin" className={cx('shell-side', slim && 'shell-side-slim')}>
      <div className="shell-brand">
        <span className="shell-logo" aria-hidden>
          S
        </span>
        <span className="shell-brand-n">Sill</span>
      </div>
      {groups.map((group) => (
        <div key={group.label} className="shell-ngrp" role="group" aria-label={group.label}>
          <div className="shell-nh" aria-hidden>
            {group.label}
          </div>
          {group.items.map((item) => {
            const Icon = ICONS[item.icon];
            const link = (
              <Link
                to={item.to}
                {...(item.type && { search: { type: item.type } })}
                className={cx('shell-ni', item === current && 'shell-ni-on')}
                aria-current={item === current ? 'page' : undefined}
                aria-label={slim ? item.label : undefined}
                activeOptions={{ exact: true }}
              >
                <Icon size={16} className="shell-ic" aria-hidden />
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

function siteName(settings: SiteSettings | undefined): string {
  if (!settings) return 'Site';
  return settings.languages[settings.default_language]?.site_name || 'Site';
}

function useSite() {
  const { data: settings } = useQuery(settingsQuery);
  return { settings, name: siteName(settings) };
}

function AccountMenu({ user, slim }: { user: User; slim: boolean }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { name: site } = useSite();
  const signOut = useMutation({
    mutationFn: logout,
    onSettled: () => {
      queryClient.clear();
      void navigate({ to: '/login' });
    },
  });
  return (
    <Menu
      label="Account"
      trigger={
        <button type="button" className="shell-me" aria-label={`Account: ${user.name}`}>
          <Avatar name={user.name} size="lg" />
          {!slim && (
            <>
              <span className="shell-me-t">
                <span className="shell-me-n">{user.name}</span>
                <span className="shell-me-s">
                  {roleName(user.role)} · {site}
                </span>
              </span>
              <ChevronsUpDown size={14} className="shell-ic" aria-hidden />
            </>
          )}
        </button>
      }
    >
      <MenuGroup label={user.email}>
        <MenuItem icon={<LogOut size={16} aria-hidden />} onClick={() => signOut.mutate()} disabled={signOut.isPending}>
          Sign out
        </MenuItem>
      </MenuGroup>
    </Menu>
  );
}

function roleName(role: string): string {
  if (role === 'administrator') return 'Admin';
  return role.charAt(0).toUpperCase() + role.slice(1);
}

function SiteSwitcher() {
  const { settings, name } = useSite();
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
      {settings?.site_url && (
        <>
          <MenuSeparator />
          <MenuItem
            icon={<ExternalLink size={16} aria-hidden />}
            onClick={() => window.open(settings.site_url, '_blank', 'noopener')}
          >
            Visit site
          </MenuItem>
        </>
      )}
    </Menu>
  );
}

function Breadcrumbs({ groups, pathname, type }: { groups: NavGroup[]; pathname: string; type: unknown }) {
  const router = useRouter();
  const trail = crumbs(groups, pathname, type);
  const last = trail[trail.length - 1];
  return (
    <>
      <nav aria-label="Breadcrumb" className="shell-crumb">
        <SiteSwitcher />
        {trail.map((c) => (
          <span key={c.label} className="shell-crumb-i">
            <ChevronRight size={14} className="shell-sep" aria-hidden />
            {c.to ? (
              <a
                href={c.to}
                onClick={(e) => {
                  e.preventDefault();
                  router.history.push(e.currentTarget.pathname);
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
      </nav>
      <span className="shell-title">{last?.label}</span>
    </>
  );
}

function Notifications() {
  const router = useRouter();
  const queryClient = useQueryClient();
  const { data } = useQuery(notificationsQuery);
  const [open, setOpen] = useState(false);
  const unread = data?.unread_count ?? 0;
  const markRead = useMutation({
    mutationFn: markAllNotificationsRead,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: shellKeys.notifications }),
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
            <Button size="sm" variant="ghost" onClick={() => markRead.mutate()} disabled={markRead.isPending}>
              Mark all read
            </Button>
          )}
        </div>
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
            <span className="shell-nt-t">{n.title}</span>
            {n.body && <span className="shell-nt-b">{n.body}</span>}
          </button>
        ))}
      </div>
    </Popover>
  );
}

function LanguageMenu({ value, onChange }: { value: string; onChange: (lang: string) => void }) {
  const { data: languages } = useQuery(languagesQuery);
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
            {languages?.find((l) => l.code === code)?.name ?? code.toUpperCase()}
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
