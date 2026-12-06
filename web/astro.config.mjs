import { defineConfig } from "astro/config";

// Static output: every page is built from the CMS API at build time.
// The API's deploy hook triggers a new build after content is published.
export default defineConfig({
  site: process.env.SITE_URL ?? "http://localhost:4321",
  output: "static",
  trailingSlash: "always",
});
