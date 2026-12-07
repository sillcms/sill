// XML sitemap generation. Kept free of Astro APIs so Bun tests can exercise it directly.
import type { Entry, Language } from "./cms";
import { blogPath, entryPath } from "./paths";

export type SitemapAlternate = { hreflang: string; href: string };
export type SitemapUrl = { loc: string; lastmod?: string; alternates: SitemapAlternate[] };
export type SitemapIndexEntry = { loc: string; lastmod?: string };

export function escapeXml(value: string): string {
  return value.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&apos;" })[c]!);
}

export function hasNoindex(entry: Pick<Entry, "seo">): boolean {
  return (entry.seo.robots ?? "").toLowerCase().includes("noindex");
}

function absolute(path: string, site: string | URL): string {
  return new URL(path, site).href;
}

function byLanguageOrder(langs: Language[]) {
  const order = new Map(langs.map((lang, index) => [lang.code, index]));
  return (a: Entry, b: Entry) => (order.get(a.lang) ?? langs.length) - (order.get(b.lang) ?? langs.length) || a.lang.localeCompare(b.lang);
}

export function alternatesFor(entry: Entry, entries: Entry[], langs: Language[], site: string | URL): SitemapAlternate[] {
  const group = entries
    .filter((candidate) => candidate.translation_group === entry.translation_group && !hasNoindex(candidate))
    .sort(byLanguageOrder(langs));
  const links = group.map((candidate) => ({
    hreflang: candidate.lang,
    href: absolute(entryPath(candidate, langs), site),
  }));
  const defaultLang = langs.find((lang) => lang.is_default)?.code;
  const defaultEntry = group.find((candidate) => candidate.lang === defaultLang);
  if (defaultEntry) {
    links.push({ hreflang: "x-default", href: absolute(entryPath(defaultEntry, langs), site) });
  }
  return links;
}

function blogIndexUrl(entries: Entry[], langs: Language[], site: string | URL, lang: string): SitemapUrl {
  const alternates = langs.map((candidate) => ({
    hreflang: candidate.code,
    href: absolute(blogPath(candidate.code, langs), site),
  }));
  const defaultLang = langs.find((candidate) => candidate.is_default)?.code;
  const defaultHref = alternates.find((candidate) => candidate.hreflang === defaultLang)?.href;
  if (defaultHref) alternates.push({ hreflang: "x-default", href: defaultHref });
  const lastmod = entries
    .filter((entry) => entry.type === "post" && entry.lang === lang && !hasNoindex(entry))
    .map((entry) => entry.updated_at)
    .sort()
    .at(-1);
  return { loc: absolute(blogPath(lang, langs), site), lastmod, alternates };
}

export function languageSitemapUrls(entries: Entry[], langs: Language[], site: string | URL, lang: string): SitemapUrl[] {
  return [
    blogIndexUrl(entries, langs, site, lang),
    ...entries
      .filter((entry) => entry.lang === lang && !hasNoindex(entry))
      .map((entry) => ({
        loc: absolute(entryPath(entry, langs), site),
        lastmod: entry.updated_at,
        alternates: alternatesFor(entry, entries, langs, site),
      })),
  ];
}

export function urlSetXml(urls: SitemapUrl[]): string {
  const body = urls
    .map((url) => {
      const alternates = url.alternates
        .map((alternate) => `    <xhtml:link rel="alternate" hreflang="${escapeXml(alternate.hreflang)}" href="${escapeXml(alternate.href)}" />`)
        .join("\n");
      const lastmod = url.lastmod ? `    <lastmod>${escapeXml(url.lastmod)}</lastmod>\n` : "";
      return `  <url>\n    <loc>${escapeXml(url.loc)}</loc>\n${lastmod}${alternates ? `${alternates}\n` : ""}  </url>`;
    })
    .join("\n");
  return `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">\n${body}${body ? "\n" : ""}</urlset>\n`;
}

export function languageSitemapXml(entries: Entry[], langs: Language[], site: string | URL, lang: string): string {
  return urlSetXml(languageSitemapUrls(entries, langs, site, lang));
}

export function sitemapIndexXml(sitemaps: SitemapIndexEntry[]): string {
  const body = sitemaps
    .map((sitemap) => {
      const lastmod = sitemap.lastmod ? `    <lastmod>${escapeXml(sitemap.lastmod)}</lastmod>\n` : "";
      return `  <sitemap>\n    <loc>${escapeXml(sitemap.loc)}</loc>\n${lastmod}  </sitemap>`;
    })
    .join("\n");
  return `<?xml version="1.0" encoding="UTF-8"?>\n<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${body}${body ? "\n" : ""}</sitemapindex>\n`;
}

// Tags the front door purges when an entry changes (content.TagsForChange):
// navigation changes purge lang:<lang>, title/body/SEO edits purge
// list:<type>:<lang>. Every language is tagged with both because hreflang
// alternates link translations in the other languages and drop the noindex
// ones; one list tag per type and language stays small where a group:<id> tag
// per translation group would grow with the site.
export function languageSitemapCacheTags(entries: Entry[], langs: Language[], lang: string): string[] {
  const types = new Set(["post", ...entries.map((entry) => entry.type)]);
  return [
    "site",
    ...langs.map((candidate) => `lang:${candidate.code}`),
    ...langs.flatMap((candidate) => [...types].map((type) => `list:${type}:${candidate.code}`)),
  ];
}
