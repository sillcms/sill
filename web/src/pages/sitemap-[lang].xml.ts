import type { APIContext, APIRoute, GetStaticPaths } from "astro";
import { contentModel, entries, languages, siteSettings, terms, type ContentModel, type Entry, type Language, type SiteSettings, type Term } from "../lib/cms";
import { isStaticOutput } from "../lib/mode";
import { cacheTagsHeader } from "../lib/cache-tags";
import { languageSitemapCacheTags, languageSitemapXml } from "../lib/sitemap";

type Props = { entries: Entry[]; langs: Language[]; terms: Term[]; settings: SiteSettings; model: ContentModel };

export const getStaticPaths = (async () => {
  const [langs, all, allTerms, settings, model] = await Promise.all([languages(), entries(), terms(), siteSettings(), contentModel()]);
  return langs.map((lang) => ({
    params: { lang: lang.code },
    props: { entries: all, langs, terms: allTerms, settings, model },
  }));
}) satisfies GetStaticPaths;

export async function languageSitemapResponse({ params, props, site }: Pick<APIContext, "params" | "props" | "site">): Promise<Response> {
  const lang = params.lang;
  if (!lang) return new Response("Not found", { status: 404 });
  const base = site ?? new URL("http://localhost:4321");
  const staticProps = isStaticOutput ? (props as Props) : undefined;
  const langs = staticProps ? staticProps.langs : await languages();
  if (!langs.some((item) => item.code === lang)) return new Response("Not found", { status: 404 });
  const [all, allTerms, settings, model] = staticProps
    ? [staticProps.entries, staticProps.terms, staticProps.settings, staticProps.model]
    : await Promise.all([entries(), terms(), siteSettings(), contentModel()]);
  const xml = languageSitemapXml(all, langs, base, lang, { terms: allTerms, settings, model });
  return new Response(xml, {
    headers: {
      "content-type": "application/xml; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(languageSitemapCacheTags(all, langs, lang, allTerms, model)),
    },
  });
}

export const GET: APIRoute = (context) => languageSitemapResponse(context);
