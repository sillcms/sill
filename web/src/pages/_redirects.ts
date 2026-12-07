// Build-time endpoint for the redirect format used by Cloudflare Pages and Netlify.
// Astro ignores underscore routes in src/pages; astro.config.mjs injects this one.
import type { APIRoute } from "astro";
import { redirects, type Redirect } from "../lib/cms";

const redirectStatuses = new Set([301, 302, 307]);
const unavailableStatuses = new Set([410, 451]);
const tokenSafe = (value: string) => !/\s/.test(value);
const targetSafe = (value: string) => value.startsWith("/") || /^https?:\/\//i.test(value);

const redirectLine = (r: Redirect) =>
  redirectStatuses.has(r.status) && tokenSafe(r.source_path) && tokenSafe(r.target) && targetSafe(r.target)
    ? `${r.source_path} ${r.target} ${r.status}`
    : null;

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
          ...unavailable.map((r) => `# ${r.status} ${r.source_path} -> ${r.target}`),
        ]
      : []),
    "",
  ].join("\n");
  return new Response(body, { headers: { "Content-Type": "text/plain; charset=utf-8" } });
};
