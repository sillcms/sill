// URL scheme (matches the sites' WPML setup): default language has no prefix.
//   page "home" -> /            page "about" -> /about/
//   post "hello" -> /blog/hello/   other languages -> /de/...
// Declared types use the URL pattern of the public content model; a pattern
// like /events/{slug} also gives the type the list page /events/. Declared
// taxonomies use theirs for their terms' archives.
// The entry a language's settings choose as home lives only at that language root.
import { builtinContentModel, type ContentModel, type ContentTaxonomy, type ContentType, type Entry, type Language, type SiteSettings } from "./cms";

export type PathEntry = Pick<Entry, "type" | "slug" | "lang">;

function prefixFor(lang: string, langs: Language[]): string {
  const match = langs.find((l) => l.code === lang);
  if (!match || match.is_default || !match.url_prefix) return "";
  return `${match.url_prefix.replace(/^\/+|\/+$/g, "")}/`;
}

export function contentType(model: ContentModel | undefined, key: string): ContentType | undefined {
  return (model ?? builtinContentModel).types.find((type) => type.key === key);
}

// Empty for a type without pages and for one the model does not declare.
function entryPathPattern(model: ContentModel | undefined, key: string): string {
  return contentType(model, key)?.url_pattern ?? "";
}

function listPathPattern(model: ContentModel | undefined, key: string): string {
  const pattern = entryPathPattern(model, key);
  if (!pattern.endsWith("/{slug}")) return "";
  const base = pattern.slice(0, -"/{slug}".length);
  return base ? `${base}/` : "";
}

// The API leaves home out for an unpublished entry and for a type without pages.
export function isConfiguredHome(e: PathEntry, settings: SiteSettings | undefined): boolean {
  const home = settings?.languages[e.lang]?.home;
  return !!home && home.type === e.type && home.slug === e.slug;
}

export function entryPath(e: PathEntry, langs: Language[], settings: SiteSettings | undefined, model?: ContentModel): string {
  const prefix = prefixFor(e.lang, langs);
  if ((e.type === "page" && e.slug === "home") || isConfiguredHome(e, settings)) return `/${prefix}`;
  const pattern = entryPathPattern(model, e.type);
  if (!pattern) return "";
  return `/${prefix}${pattern.replace(/^\/+/, "").replaceAll("{slug}", e.slug)}/`;
}

export function entryListPath(type: string, lang: string, langs: Language[], model?: ContentModel): string {
  const base = listPathPattern(model, type);
  return base ? `/${prefixFor(lang, langs)}${base.replace(/^\/+/, "")}` : "";
}

export function listableTypes(model: ContentModel | undefined): ContentType[] {
  return (model ?? builtinContentModel).types.filter((type) => listPathPattern(model, type.key) !== "");
}

export function homePath(lang: string, langs: Language[]): string {
  return `/${prefixFor(lang, langs)}`;
}

export const isBuiltinTaxonomy = (key: string): key is "category" | "tag" => key === "category" || key === "tag";

export function declaredTaxonomy(model: ContentModel | undefined, key: string): ContentTaxonomy | undefined {
  return model?.taxonomies?.find((taxonomy) => taxonomy.key === key);
}

// Empty for a taxonomy without archives and for one the model does not declare.
export function termPath(term: { taxonomy: string; slug: string; lang: string }, langs: Language[], model?: ContentModel): string {
  const pattern = isBuiltinTaxonomy(term.taxonomy) ? `/${term.taxonomy}/{slug}` : (declaredTaxonomy(model, term.taxonomy)?.url_pattern ?? "");
  if (!pattern) return "";
  return `/${prefixFor(term.lang, langs)}${pattern.replace(/^\/+/, "").replaceAll("{slug}", term.slug)}/`;
}

export function blogPath(lang: string, langs: Language[], model?: ContentModel): string {
  return entryListPath("post", lang, langs, model);
}

export function searchPath(lang: string, langs: Language[]): string {
  return `/${prefixFor(lang, langs)}search/`;
}

// Without a "home" page that another entry replaced as home: it has no address.
export function servedEntries<T extends PathEntry>(entries: T[], settings: SiteSettings | undefined): T[] {
  return entries.filter(
    (entry) => !(entry.type === "page" && entry.slug === "home") || !settings?.languages[entry.lang]?.home || isConfiguredHome(entry, settings),
  );
}

// One static route per entry that has a page.
export function staticEntryPaths<T extends PathEntry>(entries: T[], langs: Language[], settings: SiteSettings | undefined, model?: ContentModel) {
  return servedEntries(entries, settings)
    .map((entry) => ({ entry, path: entryPath(entry, langs, settings, model) }))
    .filter(({ path }) => path !== "");
}
