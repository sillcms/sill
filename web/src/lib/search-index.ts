import { execFile } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import type { AstroIntegration } from "astro";

const run = promisify(execFile);

// The interfaces, highlighter and worker that Pagefind also writes. The search
// page loads none of them (see src/scripts/static-search.ts).
const unusedFile = /^pagefind-(?!entry\.json$)/;

/** Writes the Pagefind index of a static export to pagefind/ once its pages are built. */
export function searchIndex(): AstroIntegration {
  return {
    name: "cms-search-index",
    hooks: {
      "astro:build:done": async ({ dir, pages, logger }) => {
        const count = await writeSearchIndex(fileURLToPath(dir), pages.map((page) => page.pathname));
        logger.info(`${count} pages in the search index`);
      },
    },
  };
}

/**
 * Indexes the pages that carry the sill:search tag and returns how many there
 * are. Of each page Pagefind reads the element that the theme's layout marks
 * with data-pagefind-body, so a header, menu or footer is never a match.
 * A failure rejects, so the build fails and is never published.
 */
export async function writeSearchIndex(outDir: string, paths: string[]): Promise<number> {
  const staged = mkdtempSync(join(tmpdir(), "sill-search-"));
  try {
    let count = 0;
    for (const path of paths) {
      const file = join(outDir, path, "index.html");
      const html = existsSync(file) ? readFileSync(file, "utf8") : "";
      if (!html.includes('<meta name="sill:search"')) continue;
      const copy = join(staged, path, "index.html");
      mkdirSync(dirname(copy), { recursive: true });
      writeFileSync(copy, html);
      count++;
    }
    const bundle = join(outDir, "pagefind");
    if (count === 0) {
      // Pagefind refuses to index nothing, and the search page reads this list of languages.
      mkdirSync(bundle, { recursive: true });
      writeFileSync(join(bundle, "pagefind-entry.json"), JSON.stringify({ languages: {} }));
      return 0;
    }
    // The command and not Pagefind's Node API: when its program dies, the API
    // leaves its promise open, and the build could end as if it had succeeded.
    // https://github.com/sillcms/sill/issues/513
    const command = fileURLToPath(new URL("runner/bin.cjs", import.meta.resolve("pagefind")));
    // The heading is the title, which Pagefind searches as a field of its own; excerpts would repeat it.
    await run(process.execPath, [command, "--site", staged, "--output-path", bundle, "--exclude-selectors", "h1", "--silent"]);
    for (const name of readdirSync(bundle)) {
      if (unusedFile.test(name)) rmSync(join(bundle, name));
    }
    return count;
  } finally {
    rmSync(staged, { recursive: true, force: true });
  }
}
