import type { APIRoute } from "astro";
import { tdmReservation } from "../lib/aipolicy";
import { aiPolicyCacheHeaders, siteAIPolicy } from "../lib/cms";

export async function tdmrepResponse(): Promise<Response> {
  const resolved = await siteAIPolicy();
  return new Response(JSON.stringify(tdmReservation(resolved.policy), null, 2), {
    headers: { "content-type": "application/json; charset=utf-8", ...aiPolicyCacheHeaders(resolved) },
  });
}

export const GET: APIRoute = () => tdmrepResponse();
