// Cache tags shared with the Go front door. Keep this free of Astro APIs so
// the exact contract is unit-testable with Bun.
import type { Entry, PTBlock, Term, TermTranslation } from "./cms";
import { mediaPublicBase } from "./media";
import { columnBlocks, isObj, objects, sectionEmpty, sectionHidden, text } from "./sections";

const mediaID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// The tag of an upload, addressed under /media/ or under MEDIA_PUBLIC_URL; ""
// for any other image.
export function mediaTag(src: string, publicBase = mediaPublicBase): string {
  try {
    const url = new URL(src, "https://cms.invalid");
    if (!url.pathname.startsWith("/media/") && !(publicBase && src.startsWith(publicBase))) return "";
    const name = url.pathname.split("/").pop() ?? "";
    const dot = name.lastIndexOf(".");
    const id = dot >= 0 ? name.slice(0, dot) : name;
    return mediaID.test(id) ? `media:${id.toLowerCase()}` : "";
  } catch {
    return "";
  }
}

function addImageSrc(value: unknown, found: Set<string>): void {
  if (isObj(value) && typeof value.src === "string") found.add(value.src);
}

function mediaSrcs(blocks: PTBlock[], found: Set<string>): void {
  for (const block of blocks) {
    if (block._type === "image") addImageSrc(block, found);
    if (sectionHidden(block) || sectionEmpty(block)) continue;
    switch (block._type) {
      case "sectionHero":
        addImageSrc(block.image, found);
        break;
      case "sectionQuote":
        addImageSrc(block.photo, found);
        break;
      case "sectionCards":
        for (const card of objects(block.cards)) {
          if (text(card.title).trim()) addImageSrc(card.image, found);
        }
        break;
      case "sectionLogos":
        for (const logo of objects(block.logos)) addImageSrc(logo, found);
        break;
      case "sectionColumns":
        for (const column of objects(block.columns)) mediaSrcs(columnBlocks(column), found);
        break;
    }
  }
}

// Media tags let translated alt text and captions purge the pages showing the image.
export function mediaCacheTags(blocks: PTBlock[] = []): string[] {
  const srcs = new Set<string>();
  mediaSrcs(blocks, srcs);
  return [...new Set([...srcs].map((src) => mediaTag(src)).filter(Boolean))];
}

// A page without its own og_image or a cover shows the default share image, so
// deleting that media item must purge the page.
export function shareImageCacheTags(entry: Pick<Entry, "seo"> & Partial<Pick<Entry, "cover">>, defaultShareImage: string | undefined): string[] {
  const tag = entry.seo.og_image || entry.cover ? "" : mediaTag(defaultShareImage ?? "");
  return tag ? [tag] : [];
}

// Term tags let renaming or deleting a term purge the entry pages showing it.
export function entryCacheTags(
  entry: Pick<Entry, "id" | "translation_group" | "lang"> & Partial<Pick<Entry, "body" | "cover" | "seo">>,
  terms: Pick<Term, "id">[] = [],
): string[] {
  return [
    `entry:${entry.id}`,
    `group:${entry.translation_group}`,
    `lang:${entry.lang}`,
    "site",
    ...terms.map((t) => `term:${t.id}`),
    ...mediaCacheTags(entry.body),
    ...entryImageCacheTags([entry]),
  ];
}

// A theme's entry and list pages can draw an entry's cover or its own share
// image, so a change to either media item must purge them.
export function entryImageCacheTags(entries: Partial<Pick<Entry, "cover" | "seo">>[]): string[] {
  const srcs = entries.flatMap((entry) => [entry.cover?.url ?? "", entry.seo?.og_image ?? ""]);
  return [...new Set(srcs.map((src) => mediaTag(src)).filter(Boolean))];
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
