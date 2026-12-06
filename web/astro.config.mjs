import { defineConfig } from "astro/config";

// Astro excludes underscore-prefixed files in src/pages, so inject the endpoint
// explicitly; static endpoint output keeps the extensionless dist/_redirects name.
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

// Static output: every page is built from the CMS API at build time.
// The API's deploy hook triggers a new build after content is published.
export default defineConfig({
  site: process.env.SITE_URL ?? "http://localhost:4321",
  output: "static",
  trailingSlash: "always",
  integrations: [redirectsFile()],
});
