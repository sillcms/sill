import { defineConfig } from "astro/config";
import node from "@astrojs/node";
import { fileURLToPath } from "node:url";
import { buildReport } from "./src/lib/build-report.ts";
import { pruneBuildFallbacks } from "./src/lib/redirect-fallbacks.ts";
import { sourceHash } from "./src/lib/renderer-build.ts";
import { searchIndex } from "./src/lib/search-index.ts";
import { writeStaticFavicon } from "./src/lib/static-favicon.ts";

const output = process.env.OUTPUT === "static" ? "static" : "server";
const outDir = process.env.ASTRO_OUT_DIR ?? "./dist";
// The CMS sets this for the static builds it runs, to read which page a failed
// one stopped on. A server build with a custom prerenderer does not build.
const reportPath = output === "static" ? process.env.ASTRO_BUILD_REPORT : undefined;
const siteURL = new URL(process.env.SITE_URL || "http://localhost:4321");
// Where the renderer reads uploaded media from: the front door, which serves /media/.
const mediaURL = new URL(process.env.CMS_MEDIA_URL || siteURL);
const apiURL = new URL(process.env.CMS_API_URL || "http://localhost:8795");
const rendererURL = new URL(process.env.RENDER_ORIGIN_URL || "http://localhost:4321");
const mediaPublicValue = process.env.MEDIA_PUBLIC_URL || "";
const mediaPublicURL = mediaPublicValue ? new URL(mediaPublicValue) : null;
// The address of storage key "" under MEDIA_PUBLIC_URL, built the way the API's
// S3 driver builds public URLs (MEDIA_PUBLIC_URL, then MEDIA_S3_PREFIX).
const mediaS3Prefix = (process.env.MEDIA_S3_PREFIX || "").replace(/^\/+|\/+$/g, "");
const mediaPublicBase = mediaPublicURL
  ? `${mediaPublicValue.trim().replace(/\/+$/, "")}/${mediaS3Prefix ? `${mediaS3Prefix}/` : ""}`
  : "";
// An empty port matches any port, so the scheme's default is written out.
const remotePattern = (url, pathname) => ({
  protocol: url.protocol.slice(0, -1),
  hostname: url.hostname,
  port: url.port || (url.protocol === "https:" ? "443" : "80"),
  pathname,
});
const remotePatterns = [remotePattern(mediaURL, "/media/**")];
if (mediaPublicURL) {
  remotePatterns.push(remotePattern(mediaPublicURL, "/**"));
}

// Astro excludes underscore-prefixed files in src/pages. Inject compatibility
// files explicitly so their output keeps the required URL and filename.
function policyFiles() {
  return {
    name: "cms-policy-files",
    hooks: {
      "astro:config:setup": ({ injectRoute }) => {
        if (output === "static") {
          injectRoute({ pattern: "/_redirects", entrypoint: "./src/pages/_redirects.ts", prerender: true });
          injectRoute({ pattern: "/_headers", entrypoint: "./src/pages/_headers.ts", prerender: true });
        }
        // Preview share links show drafts, which a static export never contains.
        if (output === "server") {
          injectRoute({ pattern: "/preview/[token]", entrypoint: "./src/pages/_preview.astro", prerender: false });
          injectRoute({ pattern: "/preview/[token]/site/[...path]", entrypoint: "./src/pages/_preview-site.ts", prerender: false });
          injectRoute({ pattern: "/preview/[token]/section/[key]", entrypoint: "./src/pages/_preview-section.astro", prerender: false });
          injectRoute({ pattern: "/preview/[token]/sample/[type]/[style]", entrypoint: "./src/pages/_preview-sample.astro", prerender: false });
          injectRoute({ pattern: "/_comments/[entry]/new", entrypoint: "./src/pages/_comment-form.astro", prerender: false });
          injectRoute({ pattern: "/_comments/[entry]/sent", entrypoint: "./src/pages/_comment-sent.astro", prerender: false });
        }
        // Rendered per request in server mode so it follows the runtime SITE_AI_TRAIN, like robots.txt.
        injectRoute({ pattern: "/.well-known/tdmrep.json", entrypoint: "./src/pages/_tdmrep.ts", prerender: output === "static" });
      },
      "astro:build:done": async ({ dir }) => {
        if (output !== "static") return;
        const out = fileURLToPath(dir);
        await writeStaticFavicon(out, mediaURL.origin);
        pruneBuildFallbacks(out);
      },
    },
  };
}

export default defineConfig({
  site: siteURL.href,
  output,
  outDir,
  // Static builds pass a directory that outlives each build's output, so
  // images converted for one build are reused by the next.
  ...(process.env.ASTRO_CACHE_DIR ? { cacheDir: process.env.ASTRO_CACHE_DIR } : {}),
  ...(output === "server" ? { adapter: node({ mode: "standalone" }) } : {}),
  trailingSlash: "always",
  build: {
    inlineStylesheets: "never",
  },
  integrations: [policyFiles(), ...(output === "static" ? [searchIndex()] : []), ...(reportPath ? [buildReport(reportPath)] : [])],
  // Resizing is only allowed for the media host baked in here, so pages must use the same one.
  vite: {
    build: {
      assetsInlineLimit: 0,
    },
    define: {
      __CMS_MEDIA_ORIGIN__: JSON.stringify(mediaURL.origin),
      __CMS_MEDIA_PUBLIC_ORIGIN__: JSON.stringify(mediaPublicURL ? mediaPublicURL.origin : ""),
      __CMS_MEDIA_PUBLIC_BASE__: JSON.stringify(mediaPublicBase),
      __SILL_SITE_ORIGIN__: JSON.stringify(siteURL.origin),
      __CMS_API_ORIGIN__: JSON.stringify(apiURL.origin),
      __CMS_RENDERER_ORIGIN__: JSON.stringify(rendererURL.origin),
      __SILL_BUILD__: JSON.stringify(sourceHash(fileURLToPath(new URL(".", import.meta.url)), [siteURL.href, mediaURL.origin, mediaPublicBase, apiURL.origin, rendererURL.origin])),
    },
  },
  image: {
    layout: "constrained",
    responsiveStyles: true,
    remotePatterns,
    // Uploads are capped at 40 megapixels; anything larger is not decoded.
    service: { entrypoint: "./src/lib/image-service.ts", config: { limitInputPixels: 40_000_000 } },
  },
});
