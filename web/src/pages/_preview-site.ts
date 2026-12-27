// The site's own pages in a theme an administrator is trying out, at
// /preview/TOKEN/site/PATH. The page itself is drawn by the route visitors get.
// Served only in server mode and only for the token of a theme preview.
import type { APIContext, APIRoute } from "astro";
import { previewTheme, previewWithTheme } from "../lib/cms";
import { previewedPath, previewHref, previewLinks } from "../lib/theme-preview";

const messages = {
  "expired": [410, "This preview has expired. Open it again from the admin."],
  "signed-out": [401, "Your session has ended. Sign in to the admin again to see this preview."],
  "forbidden": [403, "Your account may no longer change the theme."],
  "not-found": [404, "This preview has ended. Open it again from the admin."],
} as const;

export type ThemePreviewContext = Pick<APIContext, "params" | "url" | "site" | "rewrite">;

export async function themePreviewResponse(context: ThemePreviewContext): Promise<Response> {
  const headers = new Headers({
    "Cache-Control": "private, no-store",
    "X-Robots-Tag": "noindex, nofollow",
    "Referrer-Policy": "no-referrer",
  });
  const token = context.params.token ?? "";
  // Astro has decoded the path once and decodes it again for the page it rewrites to.
  const asked = context.params.path ?? "";
  const path = /%[0-7][0-9a-f]/i.test(asked) ? "" : previewedPath(asked);
  const preview = await previewTheme(token);
  headers.set("X-Sill-Preview-State", preview.state);
  if (preview.state !== "ok" || !path) {
    const [status, message] = messages[preview.state === "ok" ? "not-found" : preview.state];
    headers.set("Content-Type", "text/plain; charset=utf-8");
    return new Response(`${message}\n`, { status, headers });
  }
  previewWithTheme(preview.theme);
  const page = await context.rewrite(`${path}${context.url.search}`);
  const base = `/preview/${token}/site/`;
  const from = new URL(path, context.site ?? context.url);
  for (const [name, value] of page.headers) {
    if (!headers.has(name) && name !== "content-length") headers.set(name, value);
  }
  const location = page.headers.get("Location");
  if (location) headers.set("Location", previewHref(location, base, from));
  const html = page.headers.get("Content-Type")?.includes("text/html");
  return new Response(html ? previewLinks(await page.text(), base, from) : page.body, { status: page.status, headers });
}

export const GET: APIRoute = (context) => themePreviewResponse(context);
