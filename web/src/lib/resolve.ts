// Resolve a public request path to the CMS resource it represents. The URL
// scheme is the one in paths.ts: the default language has no prefix, each
// declared type and taxonomy follows its URL pattern, and the home page is the
// entry chosen in the site settings or else the page whose slug is "home". A configured
// home's own address redirects to the language root, and a list's page/1/
// redirects to the list.
import { builtinContentModel, type ContentModel, type ContentType, type Language, type SiteSettings } from "./cms";
import { entryListPath, entryPath, homePath, isBuiltinTaxonomy, isConfiguredHome, termPath } from "./paths";
import { canonicalSlug } from "./slug";
import { cacheTagsHeader, siteCacheTags } from "./cache-tags";
import { homeFor } from "./site";

export type EntryResolution = { kind: "entry"; type: string; lang: string; slug: string };
export type ArchiveResolution = { kind: "archive"; type: string; lang: string; page: number };
export type TermResolution = { kind: "term"; taxonomy: string; lang: string; slug: string; page: number };
export type SearchResolution = { kind: "search"; lang: string };
// spelling marks a redirect to the canonical spelling of the path asked for.
export type RedirectResolution = { kind: "redirect"; location: string; spelling?: true };
export type NotFoundResolution = { kind: "not-found" };
export type PathResolution = EntryResolution | ArchiveResolution | TermResolution | SearchResolution | RedirectResolution | NotFoundResolution;

// No leading zeros, so every page has one URL; six digits keeps offsets sane.
const pagePattern = /^[1-9][0-9]{0,5}$/;

// The page number from a trailing ["page", "<n>"], 0 when the segments are not
// a page suffix.
function pageNumber(segments: string[]): number {
  if (segments.length !== 2) return 0;
  const [first, second] = segments;
  return first === "page" && second !== undefined && pagePattern.test(second) ? Number(second) : 0;
}

function segmentsFor(pathname: string): string[] | null {
  let path = pathname.split(/[?#]/, 1)[0] ?? "";
  try {
    path = decodeURIComponent(path);
  } catch {
    return null;
  }
  return path.split("/").filter(Boolean);
}

function defaultLanguage(langs: Language[]): Language | undefined {
  return langs.find((lang) => lang.is_default) ?? langs[0];
}

function matchLanguagePrefix(segments: string[], langs: Language[]): { lang?: Language; rest: string[] } {
  const match = langs
    .filter((lang) => !lang.is_default && lang.url_prefix)
    .map((lang) => ({ lang, prefix: lang.url_prefix.replace(/^\/+|\/+$/g, "").split("/").filter(Boolean) }))
    .filter(({ prefix }) => prefix.length > 0 && prefix.every((part, index) => segments[index] === part))
    .sort((a, b) => b.prefix.length - a.prefix.length)[0];
  if (!match) return { rest: segments };
  return { lang: match.lang, rest: segments.slice(match.prefix.length) };
}

function patternSegments(type: ContentType): string[] {
  return type.url_pattern.split("/").filter(Boolean);
}

function startsWithSegments(segments: string[], prefix: string[]): boolean {
  return prefix.every((part, index) => segments[index] === part);
}

function archiveResolution(type: ContentType, rest: string[], lang: string, langs: Language[], model: ContentModel): ArchiveResolution | RedirectResolution | undefined {
  const segments = patternSegments(type);
  if (segments.length < 2) return undefined;
  const base = segments.slice(0, -1);
  if (rest.length === base.length && startsWithSegments(rest, base)) {
    return { kind: "archive", type: type.key, lang, page: 1 };
  }
  if (rest.length !== base.length + 2 || !startsWithSegments(rest, base)) return undefined;
  const page = pageNumber(rest.slice(base.length));
  if (page === 1) return { kind: "redirect", location: entryListPath(type.key, lang, langs, model) };
  if (page > 1) return { kind: "archive", type: type.key, lang, page };
  return undefined;
}

// The decoded slug of a type's entry at rest and its canonical spelling, or
// undefined when the segments are not an entry address of the type or the slug
// breaks the grammar. A non-canonical spelling still names the entry: the
// resolver answers it with the one redirect to the canonical encoded address.
function entrySlug(type: ContentType, rest: string[]): { slug: string; canonical: string } | undefined {
  const segments = patternSegments(type);
  if (segments.length === 0 || rest.length !== segments.length || !startsWithSegments(rest, segments.slice(0, -1))) return undefined;
  const slug = rest[rest.length - 1];
  if (slug === undefined) return undefined;
  const canonical = canonicalSlug(slug);
  return canonical === null ? undefined : { slug, canonical };
}

// The key of the taxonomy whose archives are under /<segment>/.
function taxonomyAt(segment: string, model: ContentModel): string | undefined {
  if (isBuiltinTaxonomy(segment)) return segment;
  return model.taxonomies?.find((taxonomy) => taxonomy.url_pattern === `/${segment}/{slug}`)?.key;
}

// The page cache stores a tagged redirect. A spelling redirect is not tagged:
// it is answered without looking the page up, so stored ones could be made
// without end.
export function redirectResponse({ spelling, location: to }: RedirectResolution, location = to): Response {
  const headers = new Headers({ Location: location });
  if (!spelling) headers.set("X-Cache-Tags", cacheTagsHeader(siteCacheTags()));
  return new Response(null, { status: 301, headers });
}

export function resolveRequestPath(pathname: string, langs: Language[], settings?: SiteSettings, model: ContentModel = builtinContentModel): PathResolution {
  const fallback = defaultLanguage(langs);
  if (!fallback) return { kind: "not-found" };
  const segments = segmentsFor(pathname);
  if (!segments) return { kind: "not-found" };
  const { lang, rest } = matchLanguagePrefix(segments, langs);
  const activeLang = lang ?? fallback;
  const entry = (type: string, slug: string): EntryResolution | RedirectResolution =>
    isConfiguredHome({ type, lang: activeLang.code, slug }, settings)
      ? { kind: "redirect", location: homePath(activeLang.code, langs) }
      : { kind: "entry", type, lang: activeLang.code, slug };

  if (rest.length === 0) return { kind: "entry", lang: activeLang.code, ...homeFor(settings, activeLang.code) };
  if (rest.length === 1 && rest[0] === "search") return { kind: "search", lang: activeLang.code };

  const taxonomy = taxonomyAt(rest[0] ?? "", model);
  if (taxonomy && (rest.length === 2 || rest.length === 4)) {
    const slug = rest[1];
    const canonical = slug === undefined ? null : canonicalSlug(slug);
    if (slug === undefined || canonical === null) return { kind: "not-found" };
    const page = rest.length === 2 ? 1 : pageNumber(rest.slice(2));
    if (page === 0) return { kind: "not-found" };
    if (canonical !== slug || rest.length === 4 && page === 1) {
      const base = termPath({ taxonomy, slug: canonical, lang: activeLang.code }, langs, model);
      const target = page > 1 ? `${base}page/${page}/` : base;
      return { kind: "redirect", location: encodeURI(target), ...(canonical !== slug && { spelling: true }) };
    }
    return { kind: "term", taxonomy, lang: activeLang.code, slug, page };
  }

  for (const type of model.types) {
    const archive = archiveResolution(type, rest, activeLang.code, langs, model);
    if (archive) return archive;
  }
  for (const type of model.types) {
    const match = entrySlug(type, rest);
    if (!match) continue;
    if (match.canonical !== match.slug) {
      // The redirect is worked out from the path alone; whether the page
      // exists is the next request's lookup, so an ordinary hit costs nothing.
      const target = entryPath({ type: type.key, slug: match.canonical, lang: activeLang.code }, langs, settings, model);
      if (target !== "") return { kind: "redirect", location: encodeURI(target), spelling: true };
    }
    return entry(type.key, match.canonical);
  }
  return { kind: "not-found" };
}
