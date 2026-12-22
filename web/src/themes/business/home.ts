import type { Entry, PTBlock, SiteSettings } from "../../lib/cms";
import { isKnownSection, isSection, sectionEmpty, sectionHidden, uniqueSectionAnchors } from "../../lib/sections";
import { homeFor } from "../../lib/site";

export function isHomeEntry(entry: Pick<Entry, "type" | "slug" | "lang">, settings: SiteSettings): boolean {
  const home = homeFor(settings, entry.lang);
  return entry.type === home.type && entry.slug === home.slug;
}

// Splits the home page body at each h2; a page section stands alone, since it
// brings its own background and spacing.
export function homeSections(blocks: PTBlock[], onUnknown: (type: string) => void = () => {}): PTBlock[][] {
  const sections: PTBlock[][] = [];
  let current: PTBlock[] = [];
  for (const block of uniqueSectionAnchors(blocks)) {
    if (isSection(block)) {
      if (!isKnownSection(block._type)) {
        onUnknown(block._type);
        continue;
      }
      if (sectionHidden(block) || sectionEmpty(block)) continue;
      if (current.length > 0) sections.push(current);
      sections.push([block]);
      current = [];
      continue;
    }
    if (block._type === "block" && block.style === "h2" && current.length > 0) {
      sections.push(current);
      current = [];
    }
    current.push(block);
  }
  if (current.length > 0) sections.push(current);
  return sections;
}
