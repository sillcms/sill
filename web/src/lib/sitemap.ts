// XML sitemap generation. Kept free of Astro APIs so Bun tests can exercise it directly.
import { builtinContentModel, type ContentModel, type Entry, type Language, type SiteSettings, type Term } from "./cms";
import { entryListPath, entryPath, listableTypes, servedEntries, termPath } from "./paths";
import { entryRobots } from "./seo";
import { termNoindex } from "./terms";

export type SitemapAlternate = { hreflang: string; href: string };
export type SitemapUrl = { loc: string; lastmod?: string | undefined; alternates: SitemapAlternate[] };
export type SitemapIndexEntry = { loc: string; lastmod?: string };

export function escapeXml(value: string): string {
  return value.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&apos;" })[c]!);
}

export function hasNoindex(entry: Pick<Entry, "type" | "seo">, settings?: SiteSettings): boolean {
  return entryRobots(entry, settings).toLowerCase().includes("noindex");
}

function absolute(path: string, site: string | URL): string {
  return new URL(path, site).href;
}

function byLanguageOrder(langs: Language[]) {
  const order = new Map(langs.map((lang, index) => [lang.code, index]));
  return (a: Entry, b: Entry) => (order.get(a.lang) ?? langs.length) - (order.get(b.lang) ?? langs.length) || a.lang.localeCompare(b.lang);
}

export function alternatesFor(entry: Entry, entries: Entry[], langs: Language[], site: string | URL, settings?: SiteSettings, model?: ContentModel): SitemapAlternate[] {
  const group = entries
    .filter((candidate) => candidate.translation_group === entry.translation_group && !hasNoindex(candidate, settings))
    .sort(byLanguageOrder(langs));
  const links = group.map((candidate) => ({
    hreflang: candidate.lang,
    href: absolute(entryPath(candidate, langs, settings, model), site),
  }));
  const defaultLang = langs.find((lang) => lang.is_default)?.code;
  const defaultEntry = group.find((candidate) => candidate.lang === defaultLang);
  if (defaultEntry) {
    links.push({ hreflang: "x-default", href: absolute(entryPath(defaultEntry, langs, settings, model), site) });
  }
  return links;
}

// Page 1 of a type's list offers these same links in its head.
export function archiveIndexAlternates(type: string, langs: Language[], site: string | URL, model?: ContentModel): SitemapAlternate[] {
  const alternates = langs.map((candidate) => ({
    hreflang: candidate.code,
    href: absolute(entryListPath(type, candidate.code, langs, model), site),
  }));
  const defaultLang = langs.find((candidate) => candidate.is_default)?.code;
  const defaultHref = alternates.find((candidate) => candidate.hreflang === defaultLang)?.href;
  if (defaultHref) alternates.push({ hreflang: "x-default", href: defaultHref });
  return alternates;
}

export function blogIndexAlternates(langs: Language[], site: string | URL, model?: ContentModel): SitemapAlternate[] {
  return archiveIndexAlternates("post", langs, site, model);
}

function archiveIndexUrl(type: string, entries: Entry[], langs: Language[], site: string | URL, lang: string, settings?: SiteSettings, model?: ContentModel): SitemapUrl {
  const alternates = archiveIndexAlternates(type, langs, site, model);
  const lastmod = entries
    .filter((entry) => entry.type === type && entry.lang === lang && !hasNoindex(entry, settings))
    .map((entry) => entry.updated_at)
    .sort()
    .at(-1);
  return { loc: absolute(entryListPath(type, lang, langs, model), site), lastmod, alternates };
}

// Term archives with no published entries are left out as thin pages, and so
// are noindex archives (own robots or taxonomy default) and the hreflang
// references to both. A taxonomy without archives has nothing to list.
function termUrls(terms: Term[], langs: Language[], site: string | URL, lang: string, settings?: SiteSettings, model?: ContentModel): SitemapUrl[] {
  const listed = terms.filter(
    (term) =>
      (term.count ?? 0) > 0 &&
      langs.some((candidate) => candidate.code === term.lang) &&
      termPath(term, langs, model) !== "" &&
      !termNoindex(term, settings?.seo_templates),
  );
  const defaultLang = langs.find((candidate) => candidate.is_default)?.code;
  const order = new Map(langs.map((candidate, index) => [candidate.code, index]));
  return listed
    .filter((term) => term.lang === lang)
    .map((term) => {
      const group = listed
        .filter((candidate) => candidate.taxonomy === term.taxonomy && candidate.translation_group === term.translation_group)
        .sort((a, b) => order.get(a.lang)! - order.get(b.lang)!);
      const alternates = group.length > 1 ? group.map((candidate) => ({ hreflang: candidate.lang, href: absolute(termPath(candidate, langs, model), site) })) : [];
      const defaultTerm = group.find((candidate) => candidate.lang === defaultLang);
      if (alternates.length > 0 && defaultTerm) alternates.push({ hreflang: "x-default", href: absolute(termPath(defaultTerm, langs, model), site) });
      return { loc: absolute(termPath(term, langs, model), site), alternates };
    });
}

export type LanguageSitemapOptions = { terms?: Term[]; settings?: SiteSettings; model?: ContentModel | undefined };

export function languageSitemapUrls(all: Entry[], langs: Language[], site: string | URL, lang: string, options: LanguageSitemapOptions = {}): SitemapUrl[] {
  const { terms = [], settings, model } = options;
  const entries = servedEntries(all, settings);
  return [
    ...listableTypes(model ?? builtinContentModel).map((type) => archiveIndexUrl(type.key, entries, langs, site, lang, settings, model)),
    ...entries
      .filter((entry) => entry.lang === lang && !hasNoindex(entry, settings) && entryPath(entry, langs, settings, model) !== "")
      .map((entry) => ({
        loc: absolute(entryPath(entry, langs, settings, model), site),
        lastmod: entry.updated_at,
        alternates: alternatesFor(entry, entries, langs, site, settings, model),
      })),
    ...termUrls(terms, langs, site, lang, settings, model),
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

export function languageSitemapXml(entries: Entry[], langs: Language[], site: string | URL, lang: string, options: LanguageSitemapOptions = {}): string {
  return urlSetXml(languageSitemapUrls(entries, langs, site, lang, options));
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
// Terms of every language are tagged: a sitemap lists its own term archives
// and their translations as hreflang alternates.
export function languageSitemapCacheTags(entries: Entry[], langs: Language[], _lang: string, terms: Term[] = [], model?: ContentModel): string[] {
  const types = new Set([...(model?.types ?? builtinContentModel.types).map((type) => type.key), ...entries.map((entry) => entry.type)]);
  return [
    "site",
    ...langs.map((candidate) => `lang:${candidate.code}`),
    ...langs.flatMap((candidate) => [...types].map((type) => `list:${type}:${candidate.code}`)),
    ...terms.filter((term) => termPath(term, langs, model) !== "").map((term) => `term:${term.id}`),
  ];
}
