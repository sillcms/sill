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

// mediaTag returns the media tag for a link to a stored file: a site-relative
// /media/ path, or an http(s) URL on the site's own host (site is the
// configured SITE_URL), as Go's media.RefKey reads it. A link to another host
// is not one of this site's files.
function mediaTag(src: string, site?: string | URL): string {
  try {
    let url: URL;
    if (src.startsWith("/media/")) {
      url = new URL(src, "https://cms.invalid");
    } else {
      url = new URL(src);
      if ((url.protocol !== "http:" && url.protocol !== "https:") || !site || url.host !== new URL(site).host) return "";
    }
    if (!url.pathname.startsWith("/media/")) return "";
    const name = url.pathname.split("/").pop() ?? "";
    const dot = name.lastIndexOf(".");
    const id = mediaFileID(dot >= 0 ? name.slice(0, dot) : name);
    return id ? `media:${id}` : "";
  } catch {
    return "";
  }
}

// eachString calls fn with every string in a decoded JSON value: block
// fields, mark definitions, buttons and gallery images alike.
function eachString(value: unknown, fn: (s: string) => void): void {
  if (typeof value === "string") fn(value);
  else if (Array.isArray(value)) for (const child of value) eachString(child, fn);
  else if (value && typeof value === "object") for (const child of Object.values(value)) eachString(child, fn);
}

// mediaRefTags returns the media tag of every link to a stored file in a
// value, so replacing or editing any file a page links purges that page.
function mediaRefTags(value: unknown, site?: string | URL): string[] {
  const tags = new Set<string>();
  eachString(value, (s) => {
    const tag = mediaTag(s, site);
    if (tag) tags.add(tag);
  });
  return [...tags];
}

// Media tags let translated alt text, captions and a replaced file purge the
// pages that show or link it: images, galleries, mark and button links.
export function mediaCacheTags(blocks: PTBlock[] = [], site?: string | URL): string[] {
  return mediaRefTags(blocks, site);
}

// A page without its own og_image or a cover shows the default share image, so
// deleting that media item must purge the page.
export function shareImageCacheTags(
  entry: Pick<Entry, "seo"> & Partial<Pick<Entry, "cover">>,
  defaultShareImage: string | undefined,
  site?: string | URL,
): string[] {
  const tag = entry.seo.og_image || entry.cover ? "" : mediaTag(defaultShareImage ?? "", site);
  return tag ? [tag] : [];
}

// Term tags let renaming or deleting a term purge the entry pages showing it.
export function entryCacheTags(
  entry: Pick<Entry, "id" | "translation_group" | "lang"> & Partial<Pick<Entry, "body" | "cover" | "seo">>,
  terms: Pick<Term, "id">[] = [],
  site?: string | URL,
): string[] {
  const coverTag = entry.cover ? mediaTag(entry.cover.url, site) : "";
  const shareTag = entry.seo?.og_image ? mediaTag(entry.seo.og_image, site) : "";
  return [
    `entry:${entry.id}`,
    `group:${entry.translation_group}`,
    `lang:${entry.lang}`,
    "site",
    ...terms.map((t) => `term:${t.id}`),
    ...mediaCacheTags(entry.body, site),
    ...(coverTag ? [coverTag] : []),
    ...(shareTag ? [shareTag] : []),
  ];
}

// List pages show each entry's cover, or its share image where a theme's cards
// use it, so editing or replacing one of those media items must purge the list.
export function coverCacheTags(entries: Partial<Pick<Entry, "cover" | "seo">>[], site?: string | URL): string[] {
  const tags = entries.flatMap((entry) => [entry.cover ? mediaTag(entry.cover.url, site) : "", entry.seo?.og_image ? mediaTag(entry.seo.og_image, site) : ""]);
  return [...new Set(tags.filter(Boolean))];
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
