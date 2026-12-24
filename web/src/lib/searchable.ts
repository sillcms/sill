// Which entries the search of a static export finds (#513). Server mode leaves
// the choice to the search API.
import type { ContentModel, Entry, SiteSettings } from "./cms";
import { contentType } from "./paths";
import { hasNoindex } from "./sitemap";

export function isSearchable(entry: Pick<Entry, "type" | "seo">, settings: SiteSettings, model: ContentModel): boolean {
  return contentType(model, entry.type)?.search === true && !hasNoindex(entry, settings);
}
