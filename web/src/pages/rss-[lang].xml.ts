import type { APIRoute, GetStaticPaths } from "astro";
import { cacheTagsHeader } from "../lib/cache-tags";
import { entries, languages, type Entry, type Language } from "../lib/cms";
import { feedCacheTags, rssXml } from "../lib/feed";
import { isStaticOutput } from "../lib/mode";

type Props = { posts: Entry[]; langs: Language[] };

export const getStaticPaths = (async () => {
  const langs = await languages();
  return Promise.all(langs.map(async (lang) => ({
    params: { lang: lang.code },
    props: { posts: await entries(lang.code, "post"), langs },
  })));
}) satisfies GetStaticPaths;

export const GET: APIRoute = async ({ params, props, site }) => {
  const lang = params.lang;
  if (!lang) return new Response("Not found", { status: 404 });
  const base = site ?? new URL("http://localhost:4321");
  const staticProps = isStaticOutput ? (props as Props) : undefined;
  const [posts, langs] = staticProps
    ? [staticProps.posts, staticProps.langs]
    : await Promise.all([entries(lang, "post"), languages()]);
  if (!langs.some((item) => item.code === lang)) return new Response("Not found", { status: 404 });
  const title = process.env.SITE_NAME ?? import.meta.env?.SITE_NAME ?? "Go CMS";
  const description = process.env.SITE_DESCRIPTION ?? import.meta.env?.SITE_DESCRIPTION ?? "";
  return new Response(rssXml(posts, langs, base, lang, { title, description }), {
    headers: {
      "content-type": "application/rss+xml; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(feedCacheTags(lang)),
    },
  });
};
