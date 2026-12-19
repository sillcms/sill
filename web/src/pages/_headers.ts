import type { APIRoute } from "astro";
import { staticHeaders } from "../lib/aipolicy";
import { siteAIPolicy } from "../lib/cms";

export const prerender = true;

export const GET: APIRoute = async () => {
  const noindex = process.env.SITE_NOINDEX === "1" || import.meta.env?.SITE_NOINDEX === "1";
  return new Response(staticHeaders((await siteAIPolicy()).policy, noindex), {
    headers: { "content-type": "text/plain; charset=utf-8" },
  });
};
