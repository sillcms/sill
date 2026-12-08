import type { APIRoute, GetStaticPaths } from "astro";
import { entries, languages, siteSettings, terms, type Entry, type Language, type SiteSettings, type Term } from "../lib/cms";
import { isStaticOutput } from "../lib/mode";
import { cacheTagsHeader } from "../lib/cache-tags";
import { languageSitemapCacheTags, languageSitemapXml } from "../lib/sitemap";

type Props = { entries: Entry[]; langs: Language[]; terms: Term[]; settings: SiteSettings };

export const getStaticPaths = (async () => {
  const [langs, all, allTerms, settings] = await Promise.all([languages(), entries(), terms(), siteSettings()]);
  return langs.map((lang) => ({
    params: { lang: lang.code },
    props: { entries: all, langs, terms: allTerms, settings },
  }));
}) satisfies GetStaticPaths;

export const GET: APIRoute = async ({ params, props, site }) => {
  const lang = params.lang;
  if (!lang) return new Response("Not found", { status: 404 });
  const base = site ?? new URL("http://localhost:4321");
  const staticProps = isStaticOutput ? (props as Props) : undefined;
  const [all, langs, allTerms, settings] = staticProps
    ? [staticProps.entries, staticProps.langs, staticProps.terms, staticProps.settings]
    : await Promise.all([entries(), languages(), terms(), siteSettings()]);
  if (!langs.some((item) => item.code === lang)) return new Response("Not found", { status: 404 });
  const xml = languageSitemapXml(all, langs, base, lang, { terms: allTerms, settings });
  return new Response(xml, {
    headers: {
      "content-type": "application/xml; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(languageSitemapCacheTags(all, langs, lang, allTerms)),
    },
  });
};
