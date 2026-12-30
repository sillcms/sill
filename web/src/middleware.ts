import { getImage } from "astro:assets";
import { defineMiddleware } from "astro:middleware";
import { contentSignal, entryAIPolicy } from "./lib/aipolicy";
import { siteAIPolicy, siteSettings, withRequestSettings } from "./lib/cms";
import { withEditScope } from "./lib/editable";
import { cacheTagsHeader, mediaTag } from "./lib/cache-tags";
import { imageQuality, mediaOrigin, mediaSrc } from "./lib/media";
import { rendererBuild, rendererBuildHeader } from "./lib/renderer-build";
import { htmlWithSiteIcon } from "./lib/site-icon";

const build = rendererBuild();
// The page at /preview/ itself is one of the site's own.
const previewAddress = /^\/preview\/+[^/]/i;

export const onRequest = defineMiddleware((context, next) => withEditScope(() => withSiteHeaders(context.locals, next, context.request.signal, previewAddress.test(context.url.pathname))));

// The icon is part of the finished page so a theme need not know it. The
// request's settings read is shared with the page and the AI policy.
async function siteIcon(response: Response): Promise<{ body: string; tag: string } | undefined> {
  const settings = await siteSettings().catch(() => undefined);
  const icon = settings?.site_icon;
  if (!icon) return undefined;
  const src = mediaSrc(icon.url, mediaOrigin);
  if (!src) return undefined;
  try {
    const sized = await Promise.all(
      [32, 180].map((size) => getImage({ src, width: size, height: size, format: "png", quality: imageQuality, layout: "none", version: icon.version })),
    );
    const [small, touch] = sized;
    if (!small || !touch) return undefined;
    return { body: htmlWithSiteIcon(await response.text(), { icon: small.src, appleTouch: touch.src }), tag: mediaTag(icon.url) };
  } catch {
    return undefined;
  }
}

/** Sets the site headers on a rendered response; locals carries what the route rendered. */
export function withSiteHeaders(locals: App.Locals, next: () => Promise<Response>, signal?: AbortSignal, preview = false): Promise<Response> {
  return withRequestSettings(async () => {
    const response = await next();
    const contentType = response.headers.get("content-type") ?? "";
    const headers = new Headers(response.headers);
    headers.set(rendererBuildHeader, build);

    if (contentType.includes("text/html") || contentType.includes("text/markdown")) {
      const resolved = await siteAIPolicy();
      headers.set("Content-Signal", contentSignal(entryAIPolicy(resolved.policy, locals.entryAIUsage)));
      // A page that signals the environment fallback must not stay cached past the outage.
      if (!resolved.stored) headers.set("Cache-Control", "no-store");
    }
    let body: BodyInit | null = response.body;
    if (contentType.includes("text/html")) {
      headers.set("Speculation-Rules", '"/speculationrules.json"');
      const icon = await siteIcon(response);
      if (icon) {
        body = icon.body;
        headers.delete("content-length");
        headers.delete("etag");
        if (icon.tag) {
          const tags = (headers.get("X-Cache-Tags") ?? "").split(",").map((tag) => tag.trim()).filter(Boolean);
          headers.set("X-Cache-Tags", cacheTagsHeader([...tags, icon.tag]));
        }
      }
    }
    if (process.env.SITE_NOINDEX === "1" || import.meta.env?.SITE_NOINDEX === "1") {
      headers.set("X-Robots-Tag", "noindex, nofollow");
    }

    return new Response(body, {
      status: response.status,
      statusText: response.statusText,
      headers,
    });
  }, signal, preview);
}
