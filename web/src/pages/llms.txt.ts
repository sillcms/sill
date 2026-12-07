import type { APIRoute } from "astro";
import { entries, languages } from "../lib/cms";
import { cacheTagsHeader } from "../lib/cache-tags";
import { llmsCacheTags, llmsText } from "../lib/llms";

export const GET: APIRoute = async ({ site }) => {
  const [all, langs] = await Promise.all([entries(), languages()]);
  const siteName = process.env.SITE_NAME ?? import.meta.env?.SITE_NAME ?? "Go CMS";
  const description = process.env.SITE_DESCRIPTION ?? import.meta.env?.SITE_DESCRIPTION ?? "";
  return new Response(llmsText(all, langs, site!, siteName, description), {
    headers: {
      "content-type": "text/plain; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
};
