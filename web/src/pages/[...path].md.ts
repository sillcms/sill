import type { APIRoute, GetStaticPaths } from "astro";
import { surfaceOn } from "../lib/agentswitches";
import { contentModel, entries, languages, publishedEntry, siteSettings, type ContentModel, type Entry, type Language, type SiteSettings } from "../lib/cms";
import { cacheTagsHeader, entryCacheTags, siteCacheTags } from "../lib/cache-tags";
import { entryMarkdown, htmlPathForMirror, markdownMirrorPath } from "../lib/markdown";
import { withGlobals } from "../lib/globals";
import { isStaticOutput } from "../lib/mode";
import { entryPath, staticEntryPaths } from "../lib/paths";
import { resolveRequestPath } from "../lib/resolve";

type Props = { entry: Entry; langs: Language[]; settings: SiteSettings; model: ContentModel };

export const getStaticPaths = (async () => {
  const [langs, all, settings, model] = await Promise.all([languages(), entries(), siteSettings(), contentModel()]);
  if (!surfaceOn(settings, "markdown_copies")) return [];
  return staticEntryPaths(all, langs, settings, model).flatMap(({ entry, path }) => {
    const mirror = markdownMirrorPath(path);
    return mirror ? [{ params: { path: mirror.slice(1, -3) }, props: { entry, langs, settings, model } }] : [];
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
  let model: ContentModel | undefined;

  if (isStaticOutput) {
    const staticProps = props;
    entry = staticProps.entry;
    langs = staticProps.langs ?? [];
    settings = staticProps.settings;
    model = staticProps.model;
  } else {
    [langs, settings, model] = await Promise.all([languages(), siteSettings(), contentModel()]);
    if (!surfaceOn(settings, "markdown_copies")) return notFound();
    const htmlPath = htmlPathForMirror(new URL(request.url).pathname);
    const resolution = htmlPath ? resolveRequestPath(htmlPath, langs, settings, model) : { kind: "not-found" as const };
    if (resolution.kind === "redirect") {
      const mirror = markdownMirrorPath(resolution.location);
      // Only entries have a Markdown copy.
      if (mirror === "" || resolveRequestPath(resolution.location, langs, settings, model).kind !== "entry") return notFound();
      return new Response(null, {
        status: 301,
        headers: { Location: mirror, "X-Cache-Tags": cacheTagsHeader(siteCacheTags()) },
      });
    }
    if (resolution.kind !== "entry") return notFound();
    entry = (await publishedEntry(resolution.type, resolution.lang, resolution.slug))?.entry;
  }

  if (!entry) return notFound();
  entry = await withGlobals(entry, locals);
  locals.entryAIUsage = entry.seo.ai_usage;
  const canonical = entry.seo.canonical || new URL(entryPath(entry, langs, settings, model), site).href;
  return new Response(entryMarkdown(entry, canonical, site, model?.types.find((type) => type.key === entry.type)), {
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "X-Cache-Tags": cacheTagsHeader(entryCacheTags(entry)),
    },
  });
}

export const GET: APIRoute = ({ locals, props, request, site }) => markdownCopyResponse({ locals, props, request, site: site! });
