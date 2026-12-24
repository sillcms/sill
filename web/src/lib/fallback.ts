// Language fallback as the public API applies it: where a content type falls
// back, a language without a published translation of a default-language
// entry shows that entry. Static builds use these to produce the same pages.
import { builtinContentModel, type ContentModel, type Entry, type Language, type SiteSettings } from "./cms";
import { staticEntryPaths, type PathEntry } from "./paths";

export function fallsBack(settings: SiteSettings | undefined, type: Entry["type"]): boolean {
  return settings?.language_fallback?.[type] === "default";
}

// The language whose entries a list in lang borrows, if it borrows any.
export function fallbackLanguage(lang: string, type: Entry["type"], langs: Language[], settings: SiteSettings | undefined): string | undefined {
  const fallback = langs.find((language) => language.is_default)?.code;
  return fallback && fallback !== lang && fallsBack(settings, type) ? fallback : undefined;
}

export type ListedEntry = Pick<Entry, "type" | "lang" | "translation_group">;

// The entries of one type that lang shows, in the order of all.
export function shownIn<T extends ListedEntry>(all: T[], type: Entry["type"], lang: string, langs: Language[], settings: SiteSettings | undefined): T[] {
  const fallback = fallbackLanguage(lang, type, langs, settings);
  const translated = new Set(all.filter((entry) => entry.lang === lang).map((entry) => entry.translation_group));
  return all.filter(
    (entry) => entry.type === type && (entry.lang === lang || (entry.lang === fallback && !translated.has(entry.translation_group))),
  );
}

// The entry the public API answers for type, lang and slug: lang's own first.
export function findShown(all: Entry[], wanted: PathEntry, langs: Language[], settings: SiteSettings | undefined): Entry | undefined {
  const matches = shownIn(all, wanted.type, wanted.lang, langs, settings).filter((entry) => entry.slug === wanted.slug);
  return matches.find((entry) => entry.lang === wanted.lang) ?? matches[0];
}

// The addresses in other languages that show a default-language entry, minus
// any an entry of that language already owns.
export function fallbackEntryPaths(all: Entry[], langs: Language[], settings: SiteSettings | undefined, model?: ContentModel): { entry: PathEntry; path: string }[] {
  const taken = new Set(staticEntryPaths(all, langs, settings, model).map(({ path }) => path));
  return langs.flatMap((language) => {
    const borrowed = (model ?? builtinContentModel).types.map((type) => type.key)
      .flatMap((type) => shownIn(all, type, language.code, langs, settings))
      .filter((entry) => entry.lang !== language.code)
      .map((entry) => ({ type: entry.type, slug: entry.slug, lang: language.code }));
    return staticEntryPaths(borrowed, langs, settings, model).filter(({ path }) => !taken.has(path));
  });
}
