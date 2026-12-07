// Cache tags shared with the Go front door. Keep this free of Astro APIs so
// the exact contract is unit-testable with Bun.
import type { Entry } from "./cms";

export function entryCacheTags(entry: Pick<Entry, "id" | "translation_group" | "lang">): string[] {
  return [`entry:${entry.id}`, `group:${entry.translation_group}`, `lang:${entry.lang}`, "site"];
}

export function listCacheTags(type: string, lang: string): string[] {
  return [`list:${type}:${lang}`, `lang:${lang}`, "site"];
}

export function siteCacheTags(): string[] {
  return ["site"];
}

export function cacheTagsHeader(tags: string[]): string {
  return [...new Set(tags)].join(", ");
}
