import type { APIRoute } from "astro";
import { surfaceOff, surfaceOn } from "../lib/agentswitches";
import { contentModel, entries, languages, siteSettings } from "../lib/cms";
import { cacheTagsHeader } from "../lib/cache-tags";
import { llmsCacheTags, llmsFullByteLimit, llmsFullText } from "../lib/llms";

export async function llmsFullTxtResponse(site: URL): Promise<Response> {
  const settings = await siteSettings();
  if (!surfaceOn(settings, "llms_full_txt")) return surfaceOff();
  const [all, langs, model] = await Promise.all([entries(), languages(), contentModel()]);
  return new Response(llmsFullText(all, langs, site, llmsFullByteLimit, settings, model), {
    headers: {
      "content-type": "text/plain; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs, model)),
    },
  });
}

export const GET: APIRoute = ({ site }) => llmsFullTxtResponse(site!);
