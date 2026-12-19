import { defineMiddleware } from "astro:middleware";
import { contentSignal } from "./lib/aipolicy";
import { siteAIPolicy, withRequestSettings } from "./lib/cms";

export const onRequest = defineMiddleware((_, next) =>
  withRequestSettings(async () => {
    const response = await next();
    const contentType = response.headers.get("content-type") ?? "";
    const headers = new Headers(response.headers);

    if (contentType.includes("text/html") || contentType.includes("text/markdown")) {
      const resolved = await siteAIPolicy();
      headers.set("Content-Signal", contentSignal(resolved.policy));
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
  }),
);
