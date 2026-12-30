import type { APIRoute } from "astro";
import { surfaceOn } from "../lib/agentswitches";
import { entryAIPolicy, hasAIUsage, staticHeaders, type PageAIPolicy } from "../lib/aipolicy";
import { contentModel, entries, languages, siteAIPolicy, siteSettings } from "../lib/cms";
import { fallbackEntryPaths, findShown } from "../lib/fallback";
import { markdownMirrorPath } from "../lib/markdown";
import { staticEntryPaths } from "../lib/paths";

export const prerender = true;

export const GET: APIRoute = () => headersResponse();

export async function headersResponse(): Promise<Response> {
  const noindex = process.env.SITE_NOINDEX === "1" || import.meta.env?.SITE_NOINDEX === "1";
  const [site, all, langs, settings, model] = await Promise.all([siteAIPolicy(), entries(), languages(), siteSettings(), contentModel()]);
  const mirrors = surfaceOn(settings, "markdown_copies");
  const pages: PageAIPolicy[] = [];
  // Pages a language shows by fallback carry the shown entry's override, as in server mode.
  // Static mode builds no Markdown copy for a fallback page, so only its HTML page gets a block.
  const shown = [
    ...staticEntryPaths(all, langs, settings, model).map(({ entry, path }) => ({ entry, path, fallback: false })),
    ...fallbackEntryPaths(all, langs, settings, model).flatMap(({ entry, path }) => {
      const found = findShown(all, entry, langs, settings);
      return found ? [{ entry: found, path, fallback: true }] : [];
    }),
  ];
  for (const { entry, path, fallback } of shown) {
    if (!hasAIUsage(entry.seo.ai_usage)) continue;
    const policy = entryAIPolicy(site.policy, entry.seo.ai_usage);
    pages.push({ path, policy });
    const mirror = mirrors && !fallback ? markdownMirrorPath(path) : "";
    if (mirror) pages.push({ path: mirror, policy });
  }
  let body = staticHeaders(site.policy, noindex, pages);
  if (settings.site_icon) body += "\n/favicon.ico\n  Content-Type: image/png\n";
  return new Response(body, {
    headers: { "content-type": "text/plain; charset=utf-8" },
  });
}
