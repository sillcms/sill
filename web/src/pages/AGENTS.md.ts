import type { APIRoute } from "astro";
import { resolveAIPolicy } from "../lib/aipolicy";
import { agentsMarkdown } from "../lib/agentsmd";
import { cacheTagsHeader } from "../lib/cache-tags";
import { entries, languages, siteSettings } from "../lib/cms";
import { siteNameFor } from "../lib/site";
import { llmsCacheTags } from "../lib/llms";

export const GET: APIRoute = async ({ site }) => {
  const [all, langs, settings] = await Promise.all([entries(), languages(), siteSettings()]);
  const siteName = siteNameFor(settings, langs.find((lang) => lang.is_default)?.code ?? "");
  const description = process.env.SITE_DESCRIPTION ?? import.meta.env?.SITE_DESCRIPTION ?? "";
  return new Response(agentsMarkdown(all, langs, site!, siteName, description, resolveAIPolicy(settings.agent_settings), settings), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(llmsCacheTags(langs)),
    },
  });
};
