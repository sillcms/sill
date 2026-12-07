import type { APIRoute } from "astro";
import { entries, languages } from "../lib/cms";
import { cacheTagsHeader } from "../lib/cache-tags";
import { llmsCacheTags, llmsFullText } from "../lib/llms";

export const GET: APIRoute = async ({ site }) => {
  const [all, langs] = await Promise.all([entries(), languages()]);
  return new Response(llmsFullText(all, langs, site!), {
    headers: {
      "content-type": "text/plain; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
};
