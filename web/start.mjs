// Production entry for the server-mode renderer: Astro loads middleware and
// pages on the first request, so a bad policy setting would otherwise start
// a healthy-looking process that fails every request.
import { parseAIPolicyEnv } from "./aipolicy-env.mjs";

try {
  parseAIPolicyEnv(process.env);
} catch (err) {
  console.error(`renderer: ${err instanceof Error ? err.message : err}`);
  process.exit(1);
}

await import("./dist/server/entry.mjs");
