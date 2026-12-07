import { defineConfig } from "astro/config";
import node from "@astrojs/node";

const output = process.env.OUTPUT === "static" ? "static" : "server";

// Astro excludes underscore-prefixed files in src/pages, so inject the endpoint
// explicitly; static endpoint output keeps the extensionless dist/_redirects name.
// Redirects are a static-host compatibility feature only: in server mode the Go
// front door applies them before a request reaches Astro.
function redirectsFile() {
  return {
    name: "cms-redirects-file",
    hooks: {
      "astro:config:setup": ({ injectRoute }) => {
        injectRoute({ pattern: "/_redirects", entrypoint: "./src/pages/_redirects.ts", prerender: true });
      },
    },
  };
}

export default defineConfig({
  site: process.env.SITE_URL ?? "http://localhost:4321",
  output,
  ...(output === "server" ? { adapter: node({ mode: "standalone" }) } : {}),
  trailingSlash: "always",
  integrations: output === "static" ? [redirectsFile()] : [],
});
