// Cache tags shared with the Go front door. Keep this free of Astro APIs so
// the exact contract is unit-testable with Bun.
import type { Entry, Term, TermTranslation } from "./cms";

// Term tags let renaming or deleting a term purge the entry pages showing it.
export function entryCacheTags(entry: Pick<Entry, "id" | "translation_group" | "lang">, terms: Pick<Term, "id">[] = []): string[] {
  return [`entry:${entry.id}`, `group:${entry.translation_group}`, `lang:${entry.lang}`, "site", ...terms.map((t) => `term:${t.id}`)];
}

export function listCacheTags(type: string, lang: string): string[] {
  return [`list:${type}:${lang}`, `lang:${lang}`, "site"];
}

// A term archive lists posts, so it follows the post list as well as its own
// term; translation tags keep its hreflang links current.
export function termCacheTags(term: Pick<Term, "id" | "lang">, translations: Pick<TermTranslation, "id">[] = []): string[] {
  return [`term:${term.id}`, ...translations.map((t) => `term:${t.id}`), ...listCacheTags("post", term.lang)];
}

export function siteCacheTags(): string[] {
  return ["site"];
}

export function cacheTagsHeader(tags: string[]): string {
  return [...new Set(tags)].join(", ");
}
