// Header and footer navigation from CMS menus. Menu edits publish the "site"
// cache tag, which every rendered page already carries, so no menu tag is
// needed here.
import { menu, type Menu, type MenuItem } from "./cms";
import { mediaOutputHref } from "./media";
import { isStaticOutput } from "./mode";

export const HEADER_MENU = "main";
export const FOOTER_MENU = "footer";

// lang is set on a label the theme wrote itself, not the editor.
export type NavLink = { label: string; href?: string; newTab: boolean; children: NavLink[]; lang?: string };

// The public API already drops items whose entry is unpublished, so an item
// without an href is a heading. A heading with nothing under it is dropped.
function toLinks(items: MenuItem[]): NavLink[] {
  return items.flatMap((item) => {
    const children = toLinks(item.children ?? []);
    const link: NavLink = { label: item.label, newTab: item.new_tab, children };
    if (item.href) return [{ ...link, href: mediaOutputHref(item.href) }];
    return children.length > 0 ? [link] : [];
  });
}

// An unknown menu comes back as an empty tree, so "no items" and "no menu"
// both mean the language has not configured this location yet.
export function navLinks(menu: Pick<Menu, "items"> | null, fallback: NavLink[]): NavLink[] {
  const links = toLinks(menu?.items ?? []);
  return links.length > 0 ? links : fallback;
}

// A static build renders every page in one process; fetch each menu once.
// The server renderer must not memoize, or menu edits would never show up.
export function memoizeMenus<T>(load: (location: string, lang: string) => Promise<T>) {
  const cache = new Map<string, Promise<T>>();
  return (location: string, lang: string): Promise<T> => {
    const key = `${location}\u0000${lang}`;
    let pending = cache.get(key);
    if (!pending) {
      pending = load(location, lang);
      cache.set(key, pending);
    }
    return pending;
  };
}

export const loadMenu = isStaticOutput ? memoizeMenus(menu) : menu;
