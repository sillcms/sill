import type { APIRoute } from "astro";

const speculationRules = {
  prefetch: [{ tag: "cms-prefetch", where: { href_matches: "/*" }, eagerness: "eager" }],
  prerender: [{ tag: "cms-prerender", where: { href_matches: "/*" }, eagerness: "moderate" }],
};

export const GET: APIRoute = () =>
  new Response(`${JSON.stringify(speculationRules)}\n`, {
    headers: { "content-type": "application/speculationrules+json; charset=utf-8" },
  });
