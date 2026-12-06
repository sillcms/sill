import type { APIRoute, GetStaticPaths } from "astro";
import { entries, languages, type Entry, type Language } from "../lib/cms";
import { languageSitemapXml } from "../lib/sitemap";

type Props = { entries: Entry[]; langs: Language[] };

export const getStaticPaths = (async () => {
  const [langs, all] = await Promise.all([languages(), entries()]);
  return langs.map((lang) => ({
    params: { lang: lang.code },
    props: { entries: all, langs },
  }));
}) satisfies GetStaticPaths;

export const GET: APIRoute = ({ params, props, site }) => {
  const lang = params.lang;
  if (!lang) return new Response("Not found", { status: 404 });
  const base = site ?? new URL("http://localhost:4321");
  const { entries: all, langs } = props as Props;
  const xml = languageSitemapXml(all, langs, base, lang);
  return new Response(xml, { headers: { "content-type": "application/xml; charset=utf-8" } });
};
