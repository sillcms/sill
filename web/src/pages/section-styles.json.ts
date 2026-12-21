import type { APIRoute } from "astro";
import { sectionStylesJson } from "../lib/sections";
import { getTheme } from "../themes";

// The admin lists these in a section's Style dropdown. It reaches them through
// the API (GET /api/v1/admin/section-styles), which reads this route from the
// renderer, because the active theme is known only here.
export const GET: APIRoute = () => {
  const theme = getTheme();
  return new Response(`${JSON.stringify({ theme: theme.meta.key, styles: sectionStylesJson(theme.sectionStyles) })}\n`, {
    headers: { "content-type": "application/json; charset=utf-8" },
  });
};
