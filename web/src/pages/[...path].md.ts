import type { APIRoute, GetStaticPaths } from "astro";
import { entries, languages, publishedEntry, type Entry, type Language } from "../lib/cms";
import { cacheTagsHeader, entryCacheTags, siteCacheTags } from "../lib/cache-tags";
import { entryMarkdown, htmlPathForMirror, markdownMirrorPath } from "../lib/markdown";
import { isStaticOutput } from "../lib/mode";
import { entryPath } from "../lib/paths";
import { resolveRequestPath } from "../lib/resolve";

type Props = { entry: Entry; langs: Language[] };

export const getStaticPaths = (async () => {
  const [langs, all] = await Promise.all([languages(), entries()]);
  return all.flatMap((entry) => {
    const mirror = markdownMirrorPath(entryPath(entry, langs));
    return mirror ? [{ params: { path: mirror.slice(1, -3) }, props: { entry, langs } }] : [];
  });
}) satisfies GetStaticPaths;

function notFound(): Response {
  return new Response("Not found\n", {
    status: 404,
    headers: {
      "content-type": "text/plain; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(siteCacheTags()),
    },
  });
}

export const GET: APIRoute = async ({ props, request, site }) => {
  let entry: Entry | undefined;
  let langs: Language[];

  if (isStaticOutput) {
    const staticProps = props as Partial<Props>;
    entry = staticProps.entry;
    langs = staticProps.langs ?? [];
  } else {
    langs = await languages();
    const htmlPath = htmlPathForMirror(new URL(request.url).pathname);
    const resolution = htmlPath ? resolveRequestPath(htmlPath, langs) : { kind: "not-found" as const };
    if (resolution.kind !== "entry") return notFound();
    entry = (await publishedEntry(resolution.type, resolution.lang, resolution.slug))?.entry;
  }

  if (!entry) return notFound();
  const canonical = entry.seo.canonical || new URL(entryPath(entry, langs), site!).href;
  return new Response(entryMarkdown(entry, canonical), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(entryCacheTags(entry)),
    },
  });
};
