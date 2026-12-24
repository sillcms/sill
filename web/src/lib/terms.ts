// Term archive helpers shared by the archive route and the sitemap. Kept free
// of Astro APIs so Bun tests can exercise them directly.
import type { ContentModel, Entry, EntryTerm, Language, SeoTypeDefaults, Term, TermArchive, TermSeoTemplates, TermTranslation } from "./cms";
import { listAlternates, pagedVersions, type ListAlternate, type PageVersion } from "./pagination";
import { declaredTaxonomy, isBuiltinTaxonomy, termPath } from "./paths";


// Archive templates are plain text with %title%, %description% and %site%
// variables. Astro escapes them again for HTML output.
export function renderTermTemplate(template: string, term: Pick<Term, "name" | "description">, siteName: string): string {
  return template.replace(/%[a-z_]+%/g, (token) => {
    switch (token) {
      case "%title%":
        return term.name;
      case "%description%":
        return term.description;
      case "%site%":
        return siteName;
      default:
        return token;
    }
  });
}

export function firstText(values: (string | undefined)[]): string {
  for (const value of values) if (value?.trim()) return value;
  return "";
}

// seo_templates also holds the defaults of content types and the site-wide
// texts, so a declared taxonomy, which has no templates, must not look up its key.
function taxonomyTemplates(taxonomy: string, templates: TermSeoTemplates | undefined): SeoTypeDefaults | undefined {
  return isBuiltinTaxonomy(taxonomy) ? templates?.[taxonomy] : undefined;
}

// Per-term text wins over its taxonomy's template, which wins over the
// site-wide template; empty text keeps the archive's historical fallback, then
// the language's default description.
export function resolveTermSeo(
  term: Pick<Term, "taxonomy" | "name" | "description" | "seo">,
  templates: TermSeoTemplates | undefined,
  siteName: string,
  defaultDescription?: string,
): { title: string; description: string } {
  const type = taxonomyTemplates(term.taxonomy, templates);
  const render = (template: string | undefined) => (template ? renderTermTemplate(template, term, siteName) : "");
  return {
    title: firstText([term.seo?.title, render(type?.title), render(templates?.title), term.name]),
    description: firstText([term.seo?.description, render(type?.description), render(templates?.description), term.description, defaultDescription]),
  };
}

// A term's own robots value wins, even one without noindex; only an empty
// value falls back to its taxonomy's default, as entryRobots does for entries.
// Terms saved before robots was validated may hold a non-string value, which
// counts as absent.
export function termRobots(term: Pick<Term, "taxonomy" | "seo">, templates: TermSeoTemplates | undefined): string {
  const raw: unknown = term.seo?.robots;
  const own = typeof raw === "string" ? raw.trim() : "";
  if (own) return own;
  return taxonomyTemplates(term.taxonomy, templates)?.noindex === true ? "noindex" : "";
}

export function termNoindex(term: Pick<Term, "taxonomy" | "seo">, templates: TermSeoTemplates | undefined): boolean {
  return termRobots(term, templates).toLowerCase().includes("noindex");
}

// The archive's robots meta content, or "" for none. An empty archive adds
// noindex to the term's directives.
export function archiveRobots(term: Pick<Term, "taxonomy" | "seo">, templates: TermSeoTemplates | undefined, empty: boolean): string {
  const robots = termRobots(term, templates);
  if (!empty || robots.toLowerCase().includes("noindex")) return robots;
  return robots ? `noindex, ${robots}` : "noindex";
}

export type TermVersion = { lang: string; href: string; current: boolean };

// The archive in each active language, in the site's language order. Terms in
// languages the site does not serve are dropped, and so are translations with
// no published entries: the sitemap leaves those out as thin pages.
export function termVersions(
  term: Pick<Term, "taxonomy" | "lang" | "slug">,
  translations: Pick<TermTranslation, "lang" | "slug" | "count">[],
  langs: Language[],
  model?: ContentModel,
): TermVersion[] {
  const order = new Map(langs.map((lang, index) => [lang.code, index]));
  return [term, ...translations.filter((translation) => (translation.count ?? 0) > 0)]
    .filter((version) => order.has(version.lang))
    .sort((a, b) => order.get(a.lang)! - order.get(b.lang)!)
    .map((version) => ({
      lang: version.lang,
      href: termPath({ taxonomy: term.taxonomy, slug: version.slug, lang: version.lang }, langs, model),
      current: version.lang === term.lang,
    }));
}

// Published-entry counts by language for an archive's term and its translations.
export function archiveCounts(term: Pick<Term, "lang" | "count">, translations: Pick<TermTranslation, "lang" | "count">[]): Record<string, number> {
  return Object.fromEntries([term, ...translations].map((version) => [version.lang, version.count ?? 0]));
}

// The archive's language versions for one page, each at the same page number
// when that language has it.
export function archiveVersions(archive: Pick<TermArchive, "term" | "translations">, langs: Language[], page: number, model?: ContentModel): PageVersion[] {
  return pagedVersions(termVersions(archive.term, archive.translations, langs, model), archiveCounts(archive.term, archive.translations), page);
}

// An empty or noindex archive is left out of the sitemap and offers no
// alternates; neither does an archive with no other language. Noindex
// translations are not offered, matching the sitemap.
export function archiveAlternates(
  archive: Pick<TermArchive, "term" | "translations" | "entries">,
  langs: Language[],
  page: number,
  templates?: TermSeoTemplates,
  model?: ContentModel,
): ListAlternate[] {
  if (archive.entries.length === 0 || termNoindex(archive.term, templates)) return [];
  const taxonomy = archive.term.taxonomy;
  const translations = archive.translations.filter((translation) => !termNoindex({ taxonomy, seo: { robots: translation.robots ?? "" } }, templates));
  const versions = archiveVersions({ term: archive.term, translations }, langs, page, model);
  return versions.length > 1 ? listAlternates(versions, langs.find((lang) => lang.is_default)?.code) : [];
}

// The word shown above an archive's title.
export function taxonomyEyebrow(taxonomy: string, model: ContentModel | undefined): string {
  const word = declaredTaxonomy(model, taxonomy)?.singular ?? taxonomy;
  return word.charAt(0).toUpperCase() + word.slice(1);
}

export type EntryTermGroup = { key: string; label: string; terms: (Pick<EntryTerm, "name"> & { href: string })[] };

// An entry's terms per declared taxonomy, in declaration order, without its
// categories and tags. href is empty in a taxonomy without archives.
export function entryTermGroups(entry: Pick<Entry, "lang" | "terms">, langs: Language[], model: ContentModel | undefined): EntryTermGroup[] {
  return (model?.taxonomies ?? [])
    .map(({ key, label }) => ({
      key,
      label,
      terms: (entry.terms ?? [])
        .filter((term) => term.taxonomy === key)
        .map((term) => ({ name: term.name, href: termPath({ ...term, lang: entry.lang }, langs, model) })),
    }))
    .filter((group) => group.terms.length > 0);
}
