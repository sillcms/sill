import type { APIRoute } from "astro";
import { entries, languages, siteSettings } from "../lib/cms";
import { cacheTagsHeader } from "../lib/cache-tags";
import { llmsCacheTags, sitemapMarkdown } from "../lib/llms";

export const GET: APIRoute = async ({ site }) => {
  const [all, langs, settings] = await Promise.all([entries(), languages(), siteSettings()]);
  return new Response(sitemapMarkdown(all, langs, site!, settings), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
};
