import type { APIRoute } from "astro";
import { entries, languages } from "../lib/cms";
import { cacheTagsHeader } from "../lib/cache-tags";
import { llmsCacheTags, sitemapMarkdown } from "../lib/llms";

export const GET: APIRoute = async ({ site }) => {
  const [all, langs] = await Promise.all([entries(), languages()]);
  return new Response(sitemapMarkdown(all, langs, site!), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
};
