import type { APIRoute } from "astro";
import { aiPolicy, tdmReservation } from "../lib/aipolicy";

export const GET: APIRoute = () =>
  new Response(JSON.stringify(tdmReservation(aiPolicy), null, 2), {
    headers: { "content-type": "application/json; charset=utf-8" },
  });
