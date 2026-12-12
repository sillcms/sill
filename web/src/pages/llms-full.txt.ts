import type { APIRoute } from "astro";
import { entries, languages, siteSettings } from "../lib/cms";
import { cacheTagsHeader } from "../lib/cache-tags";
import { llmsCacheTags, llmsFullByteLimit, llmsFullText } from "../lib/llms";

export const GET: APIRoute = async ({ site }) => {
  const [all, langs, settings] = await Promise.all([entries("", "", { resolveMedia: true }), languages(), siteSettings()]);
  return new Response(llmsFullText(all, langs, site!, llmsFullByteLimit, settings), {
    headers: {
      "content-type": "text/plain; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
};
