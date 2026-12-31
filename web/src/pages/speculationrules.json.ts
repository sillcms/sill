import type { APIRoute } from "astro";
import { isStaticOutput } from "../lib/mode";

const speculationRules = {
  prefetch: [{ tag: "cms-prefetch", where: { href_matches: "/*" }, eagerness: isStaticOutput ? "moderate" : "eager" }],
  prerender: [{ tag: "cms-prerender", where: { href_matches: "/*" }, eagerness: "moderate" }],
};

export const GET: APIRoute = () =>
  new Response(`${JSON.stringify(speculationRules)}\n`, {
    headers: { "content-type": "application/speculationrules+json; charset=utf-8" },
  });
