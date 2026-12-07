import type { APIRoute } from "astro";
import { aiPolicy, staticHeaders } from "../lib/aipolicy";

export const prerender = true;

export const GET: APIRoute = () => {
  const noindex = process.env.SITE_NOINDEX === "1" || import.meta.env?.SITE_NOINDEX === "1";
  return new Response(staticHeaders(aiPolicy, noindex), {
    headers: { "content-type": "text/plain; charset=utf-8" },
  });
};
