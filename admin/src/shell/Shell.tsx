import { Dialog as BaseDialog } from "@base-ui/react/dialog";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Link,
  useNavigate,
  useRouter,
  useRouterState,
} from "@tanstack/react-router";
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
} from "lucide-react";
import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { logout, type User } from "../api";
import { leaveAfterSignOut } from "../auth";
import { entryQuery } from "../entries";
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
  navGroups,
  notificationsQuery,
  shellKeys,
  shellLanguage,
  siteQuery,
} from "../nav";
import { showToast } from "../toast";
import { Avatar } from "../ui/Avatar";
import { Button, IconButton } from "../ui/Button";
import { cx } from "../ui/cx";
import {
  Menu,
  MenuGroup,
  MenuItem,
  MenuRadioGroup,
  MenuRadioItem,
  MenuSeparator,
} from "../ui/Menu";
import { Popover, Tooltip } from "../ui/Overlay";
import "./shell.css";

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

const PHONE = "(max-width: 767px)";

function useStoredState(
  key: string,
  fallback: string,
): [string, (value: string) => void] {
  const [value, setValue] = useState(
    () => localStorage.getItem(key) ?? fallback,
  );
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
export type SlotName = "lead" | "crumb" | "status" | "action";
type Slots = Partial<Record<SlotName, HTMLElement | null>>;
const SlotContext = createContext<Slots>({});
const ContentLanguage = createContext<string | undefined>(undefined);

export function PageSlot({
  name,
  children,
}: {
  name: SlotName;
  children: ReactNode;
}) {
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

export function Shell({ user, children }: { user: User; children: ReactNode }) {
  const [sidebar, setSidebar] = useStoredState("sill.sidebar", "full");
  const [storedLang, setLang] = useStoredState("sill.lang", "");
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [actionSlot, setActionSlot] = useState<HTMLElement | null>(null);
  const [leadSlot, setLeadSlot] = useState<HTMLElement | null>(null);
  const [crumbSlot, setCrumbSlot] = useState<HTMLElement | null>(null);
  const [statusSlot, setStatusSlot] = useState<HTMLElement | null>(null);
  const site = useQuery(siteQuery);
  const requestedLang = contentLanguage(storedLang, site.data);
  const counts = useQuery({
    ...countsQuery(requestedLang),
    enabled: !site.isPending,
  });
  const lang = shellLanguage(storedLang, site.data, counts.data?.lang);
  const location = useRouterState({ select: (s) => s.location });
  const groups = navGroups(user.role, counts.data);
  const entryId = entryIdFromPath(location.pathname);
  // Disabled: the editor route's loader fetches the entry; this only reads it.
  const entry = useQuery({ ...entryQuery(entryId ?? ""), enabled: false });
  const type = entryId ? entry.data?.type : location.search.type;
  const slots = {
    lead: leadSlot,
    crumb: crumbSlot,
    status: statusSlot,
    action: actionSlot,
  };

  useEffect(() => {
    setDrawerOpen(false);
  }, [location.pathname, location.searchStr]);

  function toggleSidebar() {
    if (window.matchMedia(PHONE).matches) setDrawerOpen(true);
    else setSidebar(sidebar === "slim" ? "full" : "slim");
  }

  return (
    <SlotContext.Provider value={slots}>
      <ContentLanguage.Provider value={lang}>
        <div className="shell">
          <Sidebar
            groups={groups}
            user={user}
            slim={sidebar === "slim"}
            pathname={location.pathname}
            type={type}
          />
          <BaseDialog.Root
            open={drawerOpen}
            onOpenChange={(open: boolean) => setDrawerOpen(open)}
          >
            <BaseDialog.Portal>
              <BaseDialog.Backdrop className="ui-scrim shell-drawer-scrim" />
              <BaseDialog.Popup
                className="shell-drawer"
                aria-label="Admin menu"
              >
                <Sidebar
                  groups={groups}
                  user={user}
                  slim={false}
                  pathname={location.pathname}
                  type={type}
                />
              </BaseDialog.Popup>
            </BaseDialog.Portal>
          </BaseDialog.Root>
          <div className="shell-main">
            <header className="shell-top">
              <IconButton
                label={
                  sidebar === "slim" ? "Expand sidebar" : "Collapse sidebar"
                }
                className="shell-toggle"
                onClick={toggleSidebar}
              >
                <PanelLeft size={16} aria-hidden />
              </IconButton>
              <IconButton
                label="Open menu"
                className="shell-menu"
                onClick={toggleSidebar}
              >
                <MenuIcon size={20} aria-hidden />
              </IconButton>
              <div className="shell-lead" ref={setLeadSlot} />
              <Breadcrumbs
                groups={groups}
                pathname={location.pathname}
                type={type}
                here={entryId ? entry.data?.title : undefined}
                slot={setCrumbSlot}
              />
              <div className="shell-tools">
                <Notifications />
                <div className="shell-status" ref={setStatusSlot} />
                <LanguageMenu
                  value={lang ?? ""}
                  languages={site.data?.languages}
                  onChange={setLang}
                />
                <div className="shell-action" ref={setActionSlot} />
              </div>
              <RouteProgress />
            </header>
            <main className="shell-page">{children}</main>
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
  user: User;
  slim: boolean;
  pathname: string;
  type: unknown;
}) {
  const current = activeItem(groups, pathname, type);
  return (
    <nav
      aria-label="Admin"
      className={cx("shell-side", slim && "shell-side-slim")}
    >
      <div className="shell-brand">
        <span className="shell-logo" aria-hidden>
          S
        </span>
        <span className="shell-brand-n">Sill</span>
      </div>
      {groups.map((group) => (
        <div
          key={group.label}
          className="shell-ngrp"
          role="group"
          aria-label={group.label}
        >
          <div className="shell-nh" aria-hidden>
            {group.label}
          </div>
          {group.items.map((item) => {
            const Icon = ICONS[item.icon];
            const link = (
              <Link
                to={item.to}
                {...(item.type && { search: { type: item.type } })}
                className={cx("shell-ni", item === current && "shell-ni-on")}
                aria-current={item === current ? "page" : undefined}
                aria-label={slim ? item.label : undefined}
                activeOptions={{ exact: true }}
              >
                <Icon size={16} className="shell-ic" aria-hidden />
                <span className="shell-ni-l">{item.label}</span>
                {item.count !== undefined && (
                  <span className="shell-cnt">{item.count}</span>
                )}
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
  return { site, name: site?.name || "Site" };
}

function AccountMenu({ user, slim }: { user: User; slim: boolean }) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const { name: site } = useSite();
  // Leave only once the server has ended the session, and leave before
  // clearing, so the mounted shell cannot refetch into the emptied cache.
  const signOut = useMutation({
    mutationFn: logout,
    meta: { errorToast: false },
    onSuccess: () =>
      leaveAfterSignOut(
        (opts) => navigate(opts),
        () => queryClient.clear(),
      ),
    onError: () =>
      showToast("Could not sign out. Try again.", {
        label: "Retry",
        onClick: () => signOut.mutate(),
      }),
  });
  return (
    <Menu
      label="Account"
      trigger={
        <button
          type="button"
          className="shell-me"
          aria-label={`Account: ${user.name}`}
        >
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
        <MenuItem
          icon={<LogOut size={16} aria-hidden />}
          onClick={() => signOut.mutate()}
          disabled={signOut.isPending}
        >
          Sign out
        </MenuItem>
      </MenuGroup>
    </Menu>
  );
}

function roleName(role: string): string {
  if (role === "administrator") return "Admin";
  return role.charAt(0).toUpperCase() + role.slice(1);
}

function SiteSwitcher() {
  const { site, name } = useSite();
  return (
    <Menu
      label="Sites"
      trigger={
        <button
          type="button"
          className="shell-site"
          aria-label={`Site: ${name}, switch site`}
        >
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
            onClick={() => window.open(site.site_url, "_blank", "noopener")}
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
  slot,
}: {
  groups: NavGroup[];
  pathname: string;
  type: unknown;
  here: string | undefined;
  slot: (el: HTMLElement | null) => void;
}) {
  const router = useRouter();
  const trail = crumbs(groups, pathname, type, here);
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
                  router.history.push(
                    `${e.currentTarget.pathname}${e.currentTarget.search}`,
                  );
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
  const { data } = useQuery(notificationsQuery);
  const [open, setOpen] = useState(false);
  const unread = data?.unread_count ?? 0;
  const markRead = useMutation({
    mutationFn: markAllNotificationsRead,
    onSuccess: () =>
      queryClient.invalidateQueries({ queryKey: shellKeys.notifications }),
  });
  return (
    <Popover
      label="Notifications"
      open={open}
      onOpenChange={setOpen}
      trigger={
        <IconButton
          label={
            unread > 0 ? `Notifications, ${unread} unread` : "Notifications"
          }
          className="shell-bell"
        >
          <Bell size={16} aria-hidden />
          {unread > 0 && <span className="shell-pip" aria-hidden />}
        </IconButton>
      }
    >
      <div className="shell-nt">
        <div className="shell-nt-h">
          <span>Notifications</span>
          {unread > 0 && (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => markRead.mutate()}
              disabled={markRead.isPending}
            >
              Mark all read
            </Button>
          )}
        </div>
        {data && data.items.length === 0 && (
          <p className="shell-nt-empty">Nothing new.</p>
        )}
        {data?.items.map((n) => (
          <button
            key={n.id}
            type="button"
            className={cx(
              "shell-nt-i",
              n.read_at === null && "shell-nt-unread",
            )}
            onClick={() => {
              setOpen(false);
              if (n.link.startsWith("/") && !n.link.startsWith("//"))
                router.history.push(n.link);
            }}
          >
            <span className="shell-nt-t">
              {n.read_at === null && (
                <span className="visually-hidden">Unread: </span>
              )}
              {n.title}
            </span>
            {n.body && <span className="shell-nt-b">{n.body}</span>}
          </button>
        ))}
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
  languages: AdminSite["languages"] | undefined;
  onChange: (lang: string) => void;
}) {
  if (!value) return null;
  const codes = languages?.length ? languages.map((l) => l.code) : [value];
  return (
    <Menu
      label="Language"
      trigger={
        <Button
          size="sm"
          className="shell-lang"
          aria-label={`Language: ${value.toUpperCase()}, change`}
        >
          <Languages size={14} aria-hidden />
          {value.toUpperCase()}
          <ChevronDown size={14} className="shell-ic" aria-hidden />
        </Button>
      }
    >
      <MenuRadioGroup
        value={value}
        onValueChange={onChange}
        label="Content language"
      >
        {codes.map((code) => (
          <MenuRadioItem key={code} value={code} indicator="tick">
            {languages?.find((l) => l.code === code)?.name ||
              code.toUpperCase()}
          </MenuRadioItem>
        ))}
      </MenuRadioGroup>
    </Menu>
  );
}

function RouteProgress() {
  const pending = useRouterState({ select: (s) => s.status === "pending" });
  return pending ? (
    <span
      className="shell-progress"
      role="progressbar"
      aria-label="Loading page"
    >
      <span />
    </span>
  ) : null;
}
