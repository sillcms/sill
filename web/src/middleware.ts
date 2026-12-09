import { defineMiddleware } from "astro:middleware";
import { aiPolicy, contentSignal } from "./lib/aipolicy";

export const onRequest = defineMiddleware(async (_, next) => {
  const response = await next();
  const contentType = response.headers.get("content-type") ?? "";
  const headers = new Headers(response.headers);

  if (contentType.includes("text/html") || contentType.includes("text/markdown")) {
    headers.set("Content-Signal", contentSignal(aiPolicy));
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
});
