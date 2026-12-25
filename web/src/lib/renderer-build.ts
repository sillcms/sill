import { createHash } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

// sourceHash of the files this build was made from, set by astro.config.mjs.
declare const __SILL_BUILD__: string | undefined;

/** The header that names the renderer's build to the front door, which reads and removes it (rendererBuildHeader in api/internal/sitecache/lifetime.go). */
export const rendererBuildHeader = "X-Sill-Build";

/**
 * A hash of the files a build is made from. Two builds of the same files get the
 * same one, so renderers that were built separately count as one build.
 */
export function sourceHash(root: string, settings: readonly string[] = []): string {
  const hash = createHash("sha256").update(JSON.stringify(settings));
  const sources = readdirSync(join(root, "src"), { recursive: true, withFileTypes: true })
    .filter((file) => file.isFile())
    .map((file) => join(file.parentPath, file.name))
    .sort();
  for (const file of [join(root, "package.json"), join(root, "bun.lock"), join(root, "astro.config.mjs"), ...sources]) {
    hash.update(file.slice(root.length)).update("\0").update(readFileSync(file)).update("\0");
  }
  return hash.digest("hex");
}

/** Names what this renderer makes pages from: its build and the SITE_ variables pages read at run time, such as SITE_THEME. */
export function rendererBuild(
  build = typeof __SILL_BUILD__ === "string" ? __SILL_BUILD__ : "",
  env: Record<string, string | undefined> = process.env,
): string {
  const settings = Object.entries(env)
    .filter(([name]) => name.startsWith("SITE_") || name === "NOT_FOUND_BEACON_URL")
    .sort(([a], [b]) => (a < b ? -1 : 1));
  return createHash("sha256").update(JSON.stringify([build, settings])).digest("hex").slice(0, 16);
}
