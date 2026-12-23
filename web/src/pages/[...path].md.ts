import type { APIRoute, GetStaticPaths } from "astro";
import { surfaceOn } from "../lib/agentswitches";
import { entries, languages, publishedEntry, siteSettings, type Entry, type Language, type SiteSettings } from "../lib/cms";
import { cacheTagsHeader, entryCacheTags, siteCacheTags } from "../lib/cache-tags";
import { entryMarkdown, htmlPathForMirror, markdownMirrorPath } from "../lib/markdown";
import { withGlobals } from "../lib/globals";
import { isStaticOutput } from "../lib/mode";
import { entryPath, staticEntryPaths } from "../lib/paths";
import { resolveRequestPath } from "../lib/resolve";

type Props = { entry: Entry; langs: Language[]; settings: SiteSettings };

export const getStaticPaths = (async () => {
  const [langs, all, settings] = await Promise.all([languages(), entries(), siteSettings()]);
  if (!surfaceOn(settings, "markdown_copies")) return [];
  return staticEntryPaths(all, langs, settings).flatMap(({ entry, path }) => {
    const mirror = markdownMirrorPath(path);
    return mirror ? [{ params: { path: mirror.slice(1, -3) }, props: { entry, langs, settings } }] : [];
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

type MarkdownContext = { locals: App.Locals; props: Partial<Props>; request: Request; site: URL };

export async function markdownCopyResponse({ locals, props, request, site }: MarkdownContext): Promise<Response> {
  let entry: Entry | undefined;
  let langs: Language[];
  let settings: SiteSettings | undefined;

  if (isStaticOutput) {
    const staticProps = props;
    entry = staticProps.entry;
    langs = staticProps.langs ?? [];
    settings = staticProps.settings;
  } else {
    [langs, settings] = await Promise.all([languages(), siteSettings()]);
    if (!surfaceOn(settings, "markdown_copies")) return notFound();
    const htmlPath = htmlPathForMirror(new URL(request.url).pathname);
    const resolution = htmlPath ? resolveRequestPath(htmlPath, langs, settings) : { kind: "not-found" as const };
    if (resolution.kind !== "entry") return notFound();
    entry = (await publishedEntry(resolution.type, resolution.lang, resolution.slug))?.entry;
  }

  if (!entry) return notFound();
  entry = await withGlobals(entry, locals);
  locals.entryAIUsage = entry.seo.ai_usage;
  const canonical = entry.seo.canonical || new URL(entryPath(entry, langs, settings), site).href;
  return new Response(entryMarkdown(entry, canonical, site), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(entryCacheTags(entry)),
    },
  });
}

export const GET: APIRoute = ({ locals, props, request, site }) => markdownCopyResponse({ locals, props, request, site: site! });
