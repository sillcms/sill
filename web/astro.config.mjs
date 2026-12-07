import { defineConfig } from "astro/config";
import node from "@astrojs/node";

const output = process.env.OUTPUT === "static" ? "static" : "server";
const outDir = process.env.ASTRO_OUT_DIR ?? "./dist";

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
        // Rendered per request in server mode so it follows the runtime SITE_AI_TRAIN, like robots.txt.
        injectRoute({ pattern: "/.well-known/tdmrep.json", entrypoint: "./src/pages/_tdmrep.ts", prerender: output === "static" });
      },
    },
  };
}

export default defineConfig({
  site: process.env.SITE_URL ?? "http://localhost:4321",
  output,
  outDir,
  ...(output === "server" ? { adapter: node({ mode: "standalone" }) } : {}),
  trailingSlash: "always",
  integrations: [policyFiles()],
});
