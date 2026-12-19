import type { APIRoute } from "astro";
import { surfaceOn } from "../lib/agentswitches";
import { entryAIPolicy, hasAIUsage, staticHeaders, type PageAIPolicy } from "../lib/aipolicy";
import { entries, languages, siteAIPolicy, siteSettings } from "../lib/cms";
import { markdownMirrorPath } from "../lib/markdown";
import { staticEntryPaths } from "../lib/paths";

export const prerender = true;

export const GET: APIRoute = () => headersResponse();

export async function headersResponse(): Promise<Response> {
  const noindex = process.env.SITE_NOINDEX === "1" || import.meta.env?.SITE_NOINDEX === "1";
  const [site, all, langs, settings] = await Promise.all([siteAIPolicy(), entries(), languages(), siteSettings()]);
  const mirrors = surfaceOn(settings, "markdown_copies");
  const pages: PageAIPolicy[] = [];
  for (const { entry, path } of staticEntryPaths(all, langs, settings)) {
    if (!hasAIUsage(entry.seo.ai_usage)) continue;
    const policy = entryAIPolicy(site.policy, entry.seo.ai_usage);
    pages.push({ path, policy });
    const mirror = mirrors ? markdownMirrorPath(path) : "";
    if (mirror) pages.push({ path: mirror, policy });
  }
  return new Response(staticHeaders(site.policy, noindex, pages), {
    headers: { "content-type": "text/plain; charset=utf-8" },
  });
}
