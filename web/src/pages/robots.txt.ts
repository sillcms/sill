import type { APIRoute } from "astro";
import { robotsText } from "../lib/aipolicy";
import { aiPolicyCacheHeaders, lastStoredRobotsTxt, siteAIPolicy, siteSettings } from "../lib/cms";

export async function robotsResponse(site: URL | undefined): Promise<Response> {
  const base = site ?? new URL("http://localhost:4321");
  const noindex = process.env.SITE_NOINDEX === "1" || import.meta.env?.SITE_NOINDEX === "1";
  const settingsRead = siteSettings().catch(() => ({ robots_txt: lastStoredRobotsTxt() }));
  const resolved = await siteAIPolicy();
  const stored = (await settingsRead).robots_txt;
  const body = !noindex && stored ? stored : robotsText(resolved.policy, new URL("sitemap-index.xml", base), noindex);
  return new Response(body, { headers: { "content-type": "text/plain; charset=utf-8", ...aiPolicyCacheHeaders(resolved) } });
}

export const GET: APIRoute = ({ site }) => robotsResponse(site);
