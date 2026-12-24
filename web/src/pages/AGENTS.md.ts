import type { APIRoute } from "astro";
import { surfaceOff, surfaceOn } from "../lib/agentswitches";
import { resolveAIPolicy } from "../lib/aipolicy";
import { agentsMarkdown } from "../lib/agentsmd";
import { cacheTagsHeader } from "../lib/cache-tags";
import { contentModel, entries, languages, siteSettings } from "../lib/cms";
import { siteNameFor } from "../lib/site";
import { llmsCacheTags } from "../lib/llms";

export async function agentsMdResponse(site: URL): Promise<Response> {
  const settings = await siteSettings();
  if (!surfaceOn(settings, "agents_md")) return surfaceOff();
  const [all, langs, model] = await Promise.all([entries(), languages(), contentModel()]);
  const siteName = siteNameFor(settings, langs.find((lang) => lang.is_default)?.code ?? "");
  const description = process.env.SITE_DESCRIPTION ?? import.meta.env?.SITE_DESCRIPTION ?? "";
  return new Response(agentsMarkdown(all, langs, site, siteName, description, resolveAIPolicy(settings.agent_settings), settings, model), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs, model)),
    },
  });
}

export const GET: APIRoute = ({ site }) => agentsMdResponse(site!);
