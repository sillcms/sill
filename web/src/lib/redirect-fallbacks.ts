// Import fallbacks are redirects a WordPress import wrote. The front door
// serves one only where the site answers 404, but a static host applies every
// _redirects rule before its files. The build writes these rules in their own
// section, and once the build is finished, pruneFallbacks drops each rule whose
// source has a page or file in it.
import { existsSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join, resolve, sep } from "node:path";

export const fallbackHeader = "# Import fallbacks: only where this build has no page or file at the source.";

const isFile = (path: string) => existsSync(path) && statSync(path).isFile();

// Reports whether the host would answer source from the build in dir: a file,
// a directory's index.html (with or without the slash, which the host adds),
// or an .html file the host serves without its extension. A source it can't
// map safely onto the build counts as served, so its rule is dropped.
export const servedByBuild = (dir: string, source: string) => {
  let path: string;
  try {
    path = decodeURIComponent(source);
  } catch {
    return true;
  }
  const root = resolve(dir);
  const target = resolve(root, `.${path}`);
  if (path.includes("\0") || (target !== root && !target.startsWith(root + sep))) return true;
  const candidates = path.endsWith("/")
    ? [join(target, "index.html")]
    : [target, join(target, "index.html"), `${target}.html`];
  return candidates.some(isFile);
};

export const pruneFallbacks = (body: string, dir: string) => {
  let inSection = false;
  return body
    .split("\n")
    .filter((line) => {
      if (line === fallbackHeader) {
        inSection = true;
        return true;
      }
      if (!inSection) return true;
      if (line === "" || line.startsWith("#")) {
        inSection = false;
        return true;
      }
      return !servedByBuild(dir, line.split(" ")[0] ?? "");
    })
    .join("\n");
};

// Rewrites dir/_redirects in place, for the astro:build:done hook.
export const pruneBuildFallbacks = (dir: string) => {
  const file = join(dir, "_redirects");
  if (!existsSync(file)) return;
  writeFileSync(file, pruneFallbacks(readFileSync(file, "utf8"), dir));
};
