import { defineMiddleware } from "astro:middleware";
import { contentSignal, entryAIPolicy } from "./lib/aipolicy";
import { siteAIPolicy, withRequestSettings } from "./lib/cms";
import { withEditScope } from "./lib/editable";
import { rendererBuild, rendererBuildHeader } from "./lib/renderer-build";

const build = rendererBuild();
// The page at /preview/ itself is one of the site's own.
const previewAddress = /^\/preview\/+[^/]/i;

export const onRequest = defineMiddleware((context, next) => withEditScope(() => withSiteHeaders(context.locals, next, context.request.signal, previewAddress.test(context.url.pathname))));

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
    if (contentType.includes("text/html")) {
      headers.set("Speculation-Rules", '"/speculationrules.json"');
    }
    if (process.env.SITE_NOINDEX === "1" || import.meta.env?.SITE_NOINDEX === "1") {
      headers.set("X-Robots-Tag", "noindex, nofollow");
    }

    return new Response(response.body, {
      status: response.status,
      statusText: response.statusText,
      headers,
    });
  }, signal, preview);
}
