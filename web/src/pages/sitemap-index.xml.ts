import type { APIRoute } from "astro";
import { languages } from "../lib/cms";
import { cacheTagsHeader, siteCacheTags } from "../lib/cache-tags";
import { sitemapIndexXml } from "../lib/sitemap";

export const GET: APIRoute = async ({ site }) => {
  const base = site ?? new URL("http://localhost:4321");
  const langs = await languages();
  const xml = sitemapIndexXml(
    langs.map((lang) => ({ loc: new URL(`sitemap-${lang.code}.xml`, base).href })),
  );
  return new Response(xml, {
    headers: { "content-type": "application/xml; charset=utf-8", "X-Cache-Tags": cacheTagsHeader(siteCacheTags()) },
  });
};
