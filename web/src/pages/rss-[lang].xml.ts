import type { APIRoute, GetStaticPaths } from "astro";
import { cacheTagsHeader } from "../lib/cache-tags";
import { entries, languages, siteSettings, type Entry, type Language, type SiteSettings } from "../lib/cms";
import { feedCacheTags, rssXml } from "../lib/feed";
import { isStaticOutput } from "../lib/mode";
import { siteNameFor } from "../lib/site";

type Props = { posts: Entry[]; langs: Language[]; settings: SiteSettings };

export const getStaticPaths = (async () => {
  const [langs, settings] = await Promise.all([languages(), siteSettings()]);
  return Promise.all(langs.map(async (lang) => ({
    params: { lang: lang.code },
    props: { posts: await entries(lang.code, "post"), langs, settings },
  })));
}) satisfies GetStaticPaths;

export const GET: APIRoute = async ({ params, props, site }) => {
  const lang = params.lang;
  if (!lang) return new Response("Not found", { status: 404 });
  const base = site ?? new URL("http://localhost:4321");
  const staticProps = isStaticOutput ? (props as Props) : undefined;
  const [posts, langs, settings] = staticProps
    ? [staticProps.posts, staticProps.langs, staticProps.settings]
    : await Promise.all([entries(lang, "post"), languages(), siteSettings()]);
  if (!langs.some((item) => item.code === lang)) return new Response("Not found", { status: 404 });
  const title = siteNameFor(settings, lang);
  const description = process.env.SITE_DESCRIPTION ?? import.meta.env?.SITE_DESCRIPTION ?? "";
  return new Response(rssXml(posts, langs, base, lang, { title, description }, settings), {
    headers: {
      "content-type": "application/rss+xml; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(feedCacheTags(lang)),
    },
  });
};
