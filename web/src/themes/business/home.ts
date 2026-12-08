import type { Entry, PTBlock, SiteSettings } from "../../lib/cms";
import { homeFor } from "../../lib/site";

export function isHomeEntry(entry: Pick<Entry, "type" | "slug" | "lang">, settings: SiteSettings): boolean {
  const home = homeFor(settings, entry.lang);
  return entry.type === home.type && entry.slug === home.slug;
}

export function homeSections(blocks: PTBlock[]): PTBlock[][] {
  const sections: PTBlock[][] = [];
  let current: PTBlock[] = [];
  for (const block of blocks) {
    if (block._type === "block" && block.style === "h2" && current.length > 0) {
      sections.push(current);
      current = [];
    }
    current.push(block);
  }
  if (current.length > 0) sections.push(current);
  return sections;
}
