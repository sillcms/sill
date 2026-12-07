import type { APIRoute } from "astro";
import { aiPolicy } from "../lib/aipolicy";
import { agentsMarkdown } from "../lib/agentsmd";
import { cacheTagsHeader } from "../lib/cache-tags";
import { entries, languages } from "../lib/cms";
import { llmsCacheTags } from "../lib/llms";

export const GET: APIRoute = async ({ site }) => {
  const [all, langs] = await Promise.all([entries(), languages()]);
  const siteName = process.env.SITE_NAME ?? import.meta.env?.SITE_NAME ?? "Go CMS";
  const description = process.env.SITE_DESCRIPTION ?? import.meta.env?.SITE_DESCRIPTION ?? "";
  return new Response(agentsMarkdown(all, langs, site!, siteName, description, aiPolicy), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
};
