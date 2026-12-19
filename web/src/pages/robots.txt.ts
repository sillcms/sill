import type { APIRoute } from "astro";
import { robotsText } from "../lib/aipolicy";
import { siteAIPolicy } from "../lib/cms";

export const GET: APIRoute = async ({ site }) => {
  const base = site ?? new URL("http://localhost:4321");
  const noindex = process.env.SITE_NOINDEX === "1" || import.meta.env?.SITE_NOINDEX === "1";
  const body = robotsText(await siteAIPolicy(), new URL("sitemap-index.xml", base), noindex);
  return new Response(body, { headers: { "content-type": "text/plain; charset=utf-8" } });
};
