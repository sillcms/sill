// Build-time endpoint for the redirect format used by Cloudflare Pages and Netlify.
// Astro ignores underscore routes in src/pages; astro.config.mjs injects this one.
import type { APIRoute } from "astro";
import { contentModel, languages, redirects, siteSettings, terms, type ContentModel, type Language, type Redirect, type SiteSettings, type Term } from "../lib/cms";
import { entryListPath, entryPath, homePath, listableTypes, termPath } from "../lib/paths";
import { fallbackHeader } from "../lib/redirect-fallbacks";

const redirectStatuses = new Set([301, 302, 307]);
const unavailableStatuses = new Set([410, 451]);
// Mirrors the API's validSitePath and hasSpaceOrControl checks.
const tokenSafe = (value: string) => !/[\s\u0000-\u001f\u007f-\u009f]/.test(value);
const sitePath = (value: string) => value.startsWith("/") && !value.startsWith("//") && !value.startsWith("/\\");
const ident = /^[A-Za-z_][A-Za-z0-9_]*$/;

type SourcePattern = { params: string[]; splat: boolean; literalLength: number };

// Mirrors the API's parseSource: :name segments and a final /* are syntax the
// host shares; any other *, a bad or repeated name, or a trailing ! is not.
export const parseSource = (source: string): SourcePattern | null => {
  if (source.endsWith("!")) return null;
  const segments = source.split("/");
  const splat = segments[segments.length - 1] === "*";
  if (splat) segments.pop();
  const params: string[] = [];
  let literalLength = splat ? source.length - 1 : source.length;
  let offset = 0;
  for (const segment of segments) {
    if (segment.includes("*")) return null;
    if (segment.startsWith(":")) {
      const name = segment.slice(1);
      if (!ident.test(name) || name === "splat" || params.includes(name)) return null;
      params.push(name);
      literalLength = Math.min(literalLength, offset);
    }
    offset += segment.length + 1;
  }
  if (splat) params.push("splat");
  return { params, splat, literalLength };
};

const pathBounds = (target: string): [number, number] | null => {
  let start = 0;
  if (!target.startsWith("/")) {
    const schemeEnd = target.indexOf("://");
    if (schemeEnd < 0) return null;
    const slash = target.indexOf("/", schemeEnd + 3);
    if (slash < 0) return null;
    start = slash;
  }
  let end = target.length;
  for (const marker of ["?", "#"]) {
    const at = target.indexOf(marker, start);
    if (at >= 0) end = Math.min(end, at);
  }
  return [start, end];
};

// A pattern's target may use only its own parameters, and only in the path,
// so the host and the front door expand it the same way.
const tokensSafe = (pattern: SourcePattern, target: string) => {
  const bounds = pathBounds(target);
  for (const match of target.matchAll(/:([A-Za-z_][A-Za-z0-9_]*)/g)) {
    const name = match[1] ?? "";
    if (name === "splat" && !pattern.splat) return false;
    if (!pattern.params.length) continue;
    if (!pattern.params.includes(name)) return false;
    if (!bounds || match.index < bounds[0] || match.index >= bounds[1]) return false;
  }
  return true;
};

const targetSafe = (pattern: SourcePattern, value: string) =>
  tokenSafe(value) && (sitePath(value) || /^https?:\/\/[^/]/i.test(value)) && tokensSafe(pattern, value);

export const redirectLine = (r: Redirect) => {
  const pattern = tokenSafe(r.source_path) && sitePath(r.source_path) ? parseSource(r.source_path) : null;
  return redirectStatuses.has(r.status) && pattern && targetSafe(pattern, r.target)
    ? `${r.source_path} ${r.target} ${r.status}`
    : null;
};

// Hosts apply the first rule that matches, so rules follow the front door's
// precedence: exact sources, then patterns with the longest text before their
// first parameter or *, then a pattern without * before one with it.
export const byPrecedence = (a: Redirect, b: Redirect) => {
  const asPattern = (source: string) => {
    const p = parseSource(source);
    return p && p.params.length ? p : null;
  };
  const pa = asPattern(a.source_path);
  const pb = asPattern(b.source_path);
  if (!pa !== !pb) return pa ? 1 : -1;
  if (pa && pb && pa.literalLength !== pb.literalLength) return pb.literalLength - pa.literalLength;
  if (pa && pb && pa.splat !== pb.splat) return pa.splat ? 1 : -1;
  return a.source_path < b.source_path ? -1 : a.source_path > b.source_path ? 1 : 0;
};

export const commentLine = (r: Redirect) =>
  tokenSafe(r.source_path) && tokenSafe(r.target) ? `# ${r.status} ${r.source_path} -> ${r.target}` : null;

// A list's first page lives at the list's own address. Server mode answers
// page/1/ with a 301; a static host needs the same redirect written here.
export const firstPageLines = (langs: Language[], allTerms: Pick<Term, "taxonomy" | "slug" | "lang">[], model?: ContentModel) =>
  [
    ...langs.flatMap((lang) => listableTypes(model).map((type) => entryListPath(type.key, lang.code, langs, model))),
    ...allTerms
      .filter((term) => langs.some((lang) => lang.code === term.lang))
      .map((term) => termPath(term, langs, model))
      .filter((path) => path !== ""),
  ].map((base) => `${base}page/1/ ${base} 301`);

// An entry chosen as a language's homepage is exported at the language root only.
// Server mode redirects its own address there.
export const homeLines = (langs: Language[], settings: SiteSettings | undefined, model?: ContentModel) =>
  langs.flatMap(({ code: lang }) => {
    const chosen = settings?.languages[lang]?.home;
    const own = chosen ? entryPath({ ...chosen, lang }, langs, undefined, model) : "";
    const root = homePath(lang, langs);
    return own && own !== root ? [`${own} ${root} 301`] : [];
  });

// Mirrors the API's sourcePattern.match for a request path.
export const sourceMatches = (source: string, path: string) => {
  const pattern = parseSource(source);
  if (!pattern) return false;
  if (!pattern.params.length) return source === path;
  const segments = source.split("/");
  if (pattern.splat) segments.pop();
  const parts = path.split("/");
  if (pattern.splat ? parts.length <= segments.length : parts.length !== segments.length) return false;
  return segments.every((segment, i) => (segment.startsWith(":") ? parts[i] !== "" : parts[i] === segment));
};

// An import fallback goes last, after the generated rules, and only where no
// other rule covers its source: at the front door any editor rule wins over it,
// even a 410 or 451 this file cannot express.
export const fallbackLines = (fallbacks: Redirect[], rules: Redirect[], generated: string[]) => {
  const generatedSources = new Set(generated.map((line) => line.split(" ")[0]));
  return fallbacks
    .filter((f) => !generatedSources.has(f.source_path) && !rules.some((r) => sourceMatches(r.source_path, f.source_path)))
    .sort(byPrecedence)
    .map(redirectLine)
    .filter((line): line is string => line !== null);
};

export const redirectsFile = (all: Redirect[], langs: Language[], allTerms: Term[], model?: ContentModel, settings?: SiteSettings) => {
  const rules = all.filter((r) => !r.only_when_missing);
  const generated = [...homeLines(langs, settings, model), ...firstPageLines(langs, allTerms, model)];
  const fallbacks = fallbackLines(
    all.filter((r) => r.only_when_missing),
    rules,
    generated,
  );
  // CMS redirects come first: hosts apply the first rule that matches.
  const lines = [...[...rules].sort(byPrecedence).map(redirectLine).filter((line): line is string => line !== null), ...generated];
  const unavailable = rules.filter((r) => unavailableStatuses.has(r.status));
  return [
    "# Managed by the CMS; generated at build time.",
    ...lines,
    // astro.config.mjs prunes this section once the build is finished.
    ...(fallbacks.length ? [fallbackHeader, ...fallbacks] : []),
    ...(unavailable.length
      ? [
          "#",
          "# 410 and 451 responses cannot be represented in this file format.",
          "# Configure these statuses at the host or CDN if hard responses are required:",
          ...unavailable.map(commentLine).filter((line): line is string => line !== null),
        ]
      : []),
    "",
  ].join("\n");
};

export const GET: APIRoute = async () => {
  const [all, langs, allTerms, model, settings] = await Promise.all([redirects(), languages(), terms(), contentModel(), siteSettings()]);
  return new Response(redirectsFile(all, langs, allTerms, model, settings), { headers: { "Content-Type": "text/plain; charset=utf-8" } });
};
