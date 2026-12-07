// Build-time endpoint for the redirect format used by Cloudflare Pages and Netlify.
// Astro ignores underscore routes in src/pages; astro.config.mjs injects this one.
import type { APIRoute } from "astro";
import { redirects, type Redirect } from "../lib/cms";

const redirectStatuses = new Set([301, 302, 307]);
const unavailableStatuses = new Set([410, 451]);
// Mirrors the API's validSitePath and hasSpaceOrControl checks.
const tokenSafe = (value: string) => !/[\s\u0000-\u001f\u007f-\u009f]/.test(value);
const sitePath = (value: string) => value.startsWith("/") && !value.startsWith("//") && !value.startsWith("/\\");
// Hosts read *, :name segments and a trailing ! as syntax; the front door matches them literally.
const hostSyntax = (value: string) => /\*|\/:|!$/.test(value);
const sourceSafe = (value: string) => tokenSafe(value) && sitePath(value) && !hostSyntax(value);
const targetSafe = (value: string) => tokenSafe(value) && (sitePath(value) || /^https?:\/\/[^/]/i.test(value));

export const redirectLine = (r: Redirect) =>
  redirectStatuses.has(r.status) && sourceSafe(r.source_path) && targetSafe(r.target)
    ? `${r.source_path} ${r.target} ${r.status}`
    : null;

export const commentLine = (r: Redirect) =>
  tokenSafe(r.source_path) && tokenSafe(r.target) ? `# ${r.status} ${r.source_path} -> ${r.target}` : null;

export const GET: APIRoute = async () => {
  const all = await redirects();
  const lines = all.map(redirectLine).filter((line): line is string => line !== null);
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
