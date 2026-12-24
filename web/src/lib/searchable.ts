// Which entries the search of a static export finds (#513). Server mode leaves
// the choice to the search API.
import type { ContentModel, Entry, Language, SiteSettings } from "./cms";
import { contentType, staticEntryPaths } from "./paths";
import { hasNoindex } from "./sitemap";

export function isSearchable(entry: Pick<Entry, "type" | "seo">, settings: SiteSettings, model: ContentModel): boolean {
  return contentType(model, entry.type)?.search === true && !hasNoindex(entry, settings);
}

/**
 * Reports whether the search index has a page in lang. For a language without
 * one, Pagefind would search the language with the most pages instead.
 * https://github.com/sillcms/sill/issues/513
 */
export function hasSearchIndex(lang: string, all: Entry[], langs: Language[], settings: SiteSettings, model: ContentModel): boolean {
  return staticEntryPaths(all.filter((entry) => entry.lang === lang && isSearchable(entry, settings, model)), langs, settings, model).length > 0;
}
