import type { APIRoute } from "astro";
import { sectionStylesJson } from "../lib/sections";
import { freshSiteSettings } from "../lib/cms";
import { activeTheme, getThemeKey } from "../themes";

// The admin lists these in a section's Style dropdown. It reaches them through
// the API (GET /api/v1/admin/section-styles), which reads this route from the
// renderer, because the theme's code is only here. server_theme is the theme
// SITE_THEME names, which the site has while none is chosen in the admin.
export const GET: APIRoute = async () => {
  const theme = activeTheme(await freshSiteSettings());
  return new Response(`${JSON.stringify({ theme: theme.meta.key, server_theme: getThemeKey(), styles: sectionStylesJson(theme.sectionStyles) })}\n`, {
    headers: { "content-type": "application/json; charset=utf-8" },
  });
};
