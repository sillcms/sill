// URL scheme (matches the sites' WPML setup): default language has no prefix.
//   page "home" -> /            page "about" -> /about/
//   post "hello" -> /blog/hello/   other languages -> /de/...
import type { Entry, Language } from "./cms";

export type PathEntry = Pick<Entry, "type" | "slug" | "lang">;

function prefixFor(lang: string, langs: Language[]): string {
  const match = langs.find((l) => l.code === lang);
  if (!match || match.is_default || !match.url_prefix) return "";
  return `${match.url_prefix.replace(/^\/+|\/+$/g, "")}/`;
}

export function entryPath(e: PathEntry, langs: Language[]): string {
  const prefix = prefixFor(e.lang, langs);
  if (e.type === "page" && e.slug === "home") return `/${prefix}`;
  return e.type === "post" ? `/${prefix}blog/${e.slug}/` : `/${prefix}${e.slug}/`;
}

export function homePath(lang: string, langs: Language[]): string {
  return entryPath({ type: "page", slug: "home", lang }, langs);
}

export function termPath(term: { taxonomy: string; slug: string; lang: string }, langs: Language[]): string {
  return `/${prefixFor(term.lang, langs)}${term.taxonomy}/${term.slug}/`;
}

export function blogPath(lang: string, langs: Language[]): string {
  return `/${prefixFor(lang, langs)}blog/`;
}
