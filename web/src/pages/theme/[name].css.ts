import type { APIRoute, GetStaticPaths } from "astro";
import { themeCss } from "../../lib/theme";
import { themes } from "../../themes";

export const prerender = true;

export const getStaticPaths = (() =>
  Object.keys(themes).map((name) => ({ params: { name } }))
) satisfies GetStaticPaths;

export const GET: APIRoute = ({ params }) => {
  const theme = params.name && Object.hasOwn(themes, params.name) ? themes[params.name] : undefined;
  if (!theme) return new Response("Not found", { status: 404 });
  return new Response(`${themeCss(theme.tokens)}\n`, {
    headers: { "content-type": "text/css; charset=utf-8" },
  });
};
