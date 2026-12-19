import type { APIRoute } from "astro";
import { tdmReservation } from "../lib/aipolicy";
import { siteAIPolicy } from "../lib/cms";

export const GET: APIRoute = async () =>
  new Response(JSON.stringify(tdmReservation(await siteAIPolicy()), null, 2), {
    headers: { "content-type": "application/json; charset=utf-8" },
  });
