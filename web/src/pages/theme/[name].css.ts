import type { APIRoute, GetStaticPaths } from "astro";
import { siteSettings } from "../../lib/cms";
import { themeCss, withAccent } from "../../lib/theme";
import { readStylesheetName, stylesheetName, textOption } from "../../lib/theme-options";
import { activeTheme, themes } from "../../themes";

// A static build writes every theme's own colours and the stylesheet its pages
// link. In server mode the address says which colours to answer with, so this
// route reads no settings.
export const getStaticPaths = (async () => {
  const settings = await siteSettings();
  const active = activeTheme(settings).meta.key;
  const names = new Set([...Object.keys(themes), stylesheetName(active, textOption(settings, active, "accent"))]);
  return [...names].map((name) => ({ params: { name } }));
}) satisfies GetStaticPaths;

export const GET: APIRoute = ({ params }) => {
  const wanted = readStylesheetName(params.name ?? "");
  const theme = wanted && Object.hasOwn(themes, wanted.theme) ? themes[wanted.theme] : undefined;
  if (!theme) return new Response("Not found", { status: 404 });
  const tokens = wanted?.accent ? withAccent(theme.tokens, wanted.accent) : theme.tokens;
  return new Response(`${themeCss(tokens)}\n`, {
    // A new version of the site can change a theme's colours under the same address.
    headers: { "content-type": "text/css; charset=utf-8", "cache-control": "public, max-age=0" },
  });
};
