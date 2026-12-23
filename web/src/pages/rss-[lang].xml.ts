import type { APIRoute, GetStaticPaths } from "astro";
import { cacheTagsHeader } from "../lib/cache-tags";
import { contentModel, entries, languages, siteSettings, type ContentModel, type Entry, type Language, type SiteSettings } from "../lib/cms";
import { feedCacheTags, feedTypes, rssXml } from "../lib/feed";
import { isStaticOutput } from "../lib/mode";
import { siteNameFor } from "../lib/site";

type Props = { posts: Entry[]; langs: Language[]; settings: SiteSettings; model: ContentModel };

const feedEntries = async (lang: string, model: ContentModel) => (await Promise.all(feedTypes(model).map((type) => entries(lang, type)))).flat();

export const getStaticPaths = (async () => {
  const [langs, settings, model] = await Promise.all([languages(), siteSettings(), contentModel()]);
  return Promise.all(langs.map(async (lang) => ({
    params: { lang: lang.code },
    props: { posts: await feedEntries(lang.code, model), langs, settings, model },
  })));
}) satisfies GetStaticPaths;

export const GET: APIRoute = async ({ params, props, site }) => {
  const lang = params.lang;
  if (!lang) return new Response("Not found", { status: 404 });
  const base = site ?? new URL("http://localhost:4321");
  const staticProps = isStaticOutput ? (props as Props) : undefined;
  const [langs, settings, model] = staticProps
    ? [staticProps.langs, staticProps.settings, staticProps.model]
    : await Promise.all([languages(), siteSettings(), contentModel()]);
  if (!langs.some((item) => item.code === lang)) return new Response("Not found", { status: 404 });
  const posts = staticProps ? staticProps.posts : await feedEntries(lang, model);
  const title = siteNameFor(settings, lang);
  const description = process.env.SITE_DESCRIPTION ?? import.meta.env?.SITE_DESCRIPTION ?? "";
  return new Response(rssXml(posts, langs, base, lang, { title, description }, settings, model), {
    headers: {
      "content-type": "application/rss+xml; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(feedCacheTags(lang, model)),
    },
  });
};
