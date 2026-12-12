// Cache tags shared with the Go front door. Keep this free of Astro APIs so
// the exact contract is unit-testable with Bun.
import type { Entry, PTBlock, Term, TermTranslation } from "./cms";

// A stored file's name is its media id, then -<n> once the file was replaced
// n times (no leading zeros), as Go's media.FileID reads it.
const mediaFileName = /^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:-[1-9][0-9]{0,8})?$/i;

// mediaFileID returns the media id a stored file's name (without extension) holds, or "".
export function mediaFileID(stem: string): string {
  return mediaFileName.exec(stem)?.[1]?.toLowerCase() ?? "";
}

function mediaTag(src: string): string {
  try {
    const url = new URL(src, "https://cms.invalid");
    if (!url.pathname.startsWith("/media/")) return "";
    const name = url.pathname.split("/").pop() ?? "";
    const dot = name.lastIndexOf(".");
    const id = mediaFileID(dot >= 0 ? name.slice(0, dot) : name);
    return id ? `media:${id}` : "";
  } catch {
    return "";
  }
}

// Media tags let translated alt text and captions purge the pages showing the image.
export function mediaCacheTags(blocks: PTBlock[] = []): string[] {
  return [...new Set(blocks.filter((block) => block._type === "image" && block.src).map((block) => mediaTag(block.src!)).filter(Boolean))];
}

// A page without its own og_image or a cover shows the default share image, so
// deleting that media item must purge the page.
export function shareImageCacheTags(entry: Pick<Entry, "seo"> & Partial<Pick<Entry, "cover">>, defaultShareImage: string | undefined): string[] {
  const tag = entry.seo.og_image || entry.cover ? "" : mediaTag(defaultShareImage ?? "");
  return tag ? [tag] : [];
}

// Term tags let renaming or deleting a term purge the entry pages showing it.
export function entryCacheTags(
  entry: Pick<Entry, "id" | "translation_group" | "lang"> & Partial<Pick<Entry, "body" | "cover">>,
  terms: Pick<Term, "id">[] = [],
): string[] {
  const coverTag = entry.cover ? mediaTag(entry.cover.url) : "";
  return [
    `entry:${entry.id}`,
    `group:${entry.translation_group}`,
    `lang:${entry.lang}`,
    "site",
    ...terms.map((t) => `term:${t.id}`),
    ...mediaCacheTags(entry.body),
    ...(coverTag ? [coverTag] : []),
  ];
}

// List pages show each entry's cover, so a focal point or alt text edit to one
// of those media items must purge the list.
export function coverCacheTags(entries: Partial<Pick<Entry, "cover">>[]): string[] {
  return [...new Set(entries.map((entry) => (entry.cover ? mediaTag(entry.cover.url) : "")).filter(Boolean))];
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
