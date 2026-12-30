// Production entry for the one-container renderer: validate the policy settings
// before loading the build made with the container's runtime SITE_URL.
import { pathToFileURL } from "node:url";
import { parseAIPolicyEnv } from "./aipolicy-env.mjs";

try {
  parseAIPolicyEnv(process.env);
} catch (err) {
  console.error(`renderer: ${err instanceof Error ? err.message : err}`);
  process.exit(1);
}

const entry = process.env.RENDERER_ENTRY || "/data/renderer-dist/server/entry.mjs";
await import(pathToFileURL(entry).href);
