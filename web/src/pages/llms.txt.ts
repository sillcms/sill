import type { APIRoute } from "astro";
import { surfaceOff, surfaceOn } from "../lib/agentswitches";
import { entries, languages, siteSettings } from "../lib/cms";
import { siteNameFor } from "../lib/site";
import { cacheTagsHeader } from "../lib/cache-tags";
import { llmsCacheTags, llmsText } from "../lib/llms";

export async function llmsTxtResponse(site: URL): Promise<Response> {
  const settings = await siteSettings();
  if (!surfaceOn(settings, "llms_txt")) return surfaceOff();
  const [all, langs] = await Promise.all([entries(), languages()]);
  const siteName = siteNameFor(settings, langs.find((lang) => lang.is_default)?.code ?? "");
  const description = process.env.SITE_DESCRIPTION ?? import.meta.env?.SITE_DESCRIPTION ?? "";
  return new Response(llmsText(all, langs, site, siteName, description, settings), {
    headers: {
      "content-type": "text/plain; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
}

export const GET: APIRoute = ({ site }) => llmsTxtResponse(site!);
