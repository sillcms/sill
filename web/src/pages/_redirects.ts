// Build-time endpoint for the redirect format used by Cloudflare Pages and Netlify.
// Astro ignores underscore routes in src/pages; astro.config.mjs injects this one.
import type { APIRoute } from "astro";
import { languages, redirects, terms, type Language, type Redirect, type Term } from "../lib/cms";
import { blogPath, termPath } from "../lib/paths";

const redirectStatuses = new Set([301, 302, 307]);
const unavailableStatuses = new Set([410, 451]);
// Mirrors the API's validSitePath and hasSpaceOrControl checks.
const tokenSafe = (value: string) => !/[\s\u0000-\u001f\u007f-\u009f]/.test(value);
const sitePath = (value: string) => value.startsWith("/") && !value.startsWith("//") && !value.startsWith("/\\");
const patternSource = (value: string) => value.endsWith("/*") && value.indexOf("*") === value.length - 1;
// Hosts read *, :name segments and a trailing ! as syntax; the API allows only a trailing /*.
const hostSyntax = (value: string) => /\/:|!$/.test(value) || (value.includes("*") && !patternSource(value));
const sourceSafe = (value: string) => tokenSafe(value) && sitePath(value) && !hostSyntax(value);
const occurrences = (value: string, token: string) => value.split(token).length - 1;
const splatInPathOnly = (target: string) => {
  const total = occurrences(target, ":splat");
  let pathStart = 0;
  if (!target.startsWith("/")) {
    const schemeEnd = target.indexOf("://");
    if (schemeEnd < 0) return false;
    const slash = target.indexOf("/", schemeEnd + 3);
    if (slash < 0) return false;
    pathStart = slash;
  }
  let pathEnd = target.length;
  for (const marker of ["?", "#"]) {
    const at = target.indexOf(marker, pathStart);
    if (at >= 0) pathEnd = Math.min(pathEnd, at);
  }
  return occurrences(target.slice(pathStart, pathEnd), ":splat") === total;
};
const targetSafe = (source: string, value: string) =>
  tokenSafe(value) &&
  (sitePath(value) || /^https?:\/\/[^/]/i.test(value)) &&
  (!value.includes(":splat") || (patternSource(source) && splatInPathOnly(value)));

export const redirectLine = (r: Redirect) =>
  redirectStatuses.has(r.status) && sourceSafe(r.source_path) && targetSafe(r.source_path, r.target)
    ? `${r.source_path} ${r.target} ${r.status}`
    : null;

export const commentLine = (r: Redirect) =>
  tokenSafe(r.source_path) && tokenSafe(r.target) ? `# ${r.status} ${r.source_path} -> ${r.target}` : null;

// A list's first page lives at the list's own address. Server mode answers
// page/1/ with a 301; a static host needs the same redirect written here.
export const firstPageLines = (langs: Language[], allTerms: Term[]) =>
  [
    ...langs.map((lang) => blogPath(lang.code, langs)),
    ...allTerms.filter((term) => langs.some((lang) => lang.code === term.lang)).map((term) => termPath(term, langs)),
  ].map((base) => `${base}page/1/ ${base} 301`);

export const GET: APIRoute = async () => {
  const [all, langs, allTerms] = await Promise.all([redirects(), languages(), terms()]);
  // CMS redirects come first: hosts apply the first rule that matches.
  const lines = [...all.map(redirectLine).filter((line): line is string => line !== null), ...firstPageLines(langs, allTerms)];
  const unavailable = all.filter((r) => unavailableStatuses.has(r.status));
  const body = [
    "# Managed by the CMS; generated at build time.",
    ...lines,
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
  return new Response(body, { headers: { "Content-Type": "text/plain; charset=utf-8" } });
};
