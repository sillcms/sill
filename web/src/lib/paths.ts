// URL scheme (matches the sites' WPML setup): default language has no prefix.
//   page "home" -> /            page "about" -> /about/
//   post "hello" -> /blog/hello/   other languages -> /de/...
// The entry a language's settings choose as home lives only at that language root.
import type { Entry, Language, SiteSettings } from "./cms";

export type PathEntry = Pick<Entry, "type" | "slug" | "lang">;

function prefixFor(lang: string, langs: Language[]): string {
  const match = langs.find((l) => l.code === lang);
  if (!match || match.is_default || !match.url_prefix) return "";
  return `${match.url_prefix.replace(/^\/+|\/+$/g, "")}/`;
}

export function isConfiguredHome(e: PathEntry, settings: SiteSettings | undefined): boolean {
  const home = settings?.languages[e.lang]?.home;
  return !!home && home.type === e.type && home.slug === e.slug;
}

export function entryPath(e: PathEntry, langs: Language[], settings: SiteSettings | undefined): string {
  const prefix = prefixFor(e.lang, langs);
  if ((e.type === "page" && e.slug === "home") || isConfiguredHome(e, settings)) return `/${prefix}`;
  return e.type === "post" ? `/${prefix}blog/${e.slug}/` : `/${prefix}${e.slug}/`;
}

export function homePath(lang: string, langs: Language[]): string {
  return `/${prefixFor(lang, langs)}`;
}

export function termPath(term: { taxonomy: string; slug: string; lang: string }, langs: Language[]): string {
  return `/${prefixFor(term.lang, langs)}${term.taxonomy}/${term.slug}/`;
}

export function blogPath(lang: string, langs: Language[]): string {
  return `/${prefixFor(lang, langs)}blog/`;
}

export function searchPath(lang: string, langs: Language[]): string {
  return `/${prefixFor(lang, langs)}search/`;
}

// One static route per entry; a "home" page that another entry replaced as home gets none.
export function staticEntryPaths<T extends PathEntry>(entries: T[], langs: Language[], settings: SiteSettings | undefined) {
  return entries
    .filter((entry) => !(entry.type === "page" && entry.slug === "home") || !settings?.languages[entry.lang]?.home || isConfiguredHome(entry, settings))
    .map((entry) => ({ entry, path: entryPath(entry, langs, settings) }));
}
