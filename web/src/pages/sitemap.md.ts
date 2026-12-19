import type { APIRoute } from "astro";
import { surfaceOff, surfaceOn } from "../lib/agentswitches";
import { entries, languages, siteSettings } from "../lib/cms";
import { cacheTagsHeader } from "../lib/cache-tags";
import { llmsCacheTags, sitemapMarkdown } from "../lib/llms";

export async function sitemapMdResponse(site: URL): Promise<Response> {
  const settings = await siteSettings();
  if (!surfaceOn(settings, "sitemap_md")) return surfaceOff();
  const [all, langs] = await Promise.all([entries(), languages()]);
  return new Response(sitemapMarkdown(all, langs, site, settings), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
}

export const GET: APIRoute = ({ site }) => sitemapMdResponse(site!);
