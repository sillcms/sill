// Term archive helpers shared by the archive route and the sitemap. Kept free
// of Astro APIs so Bun tests can exercise them directly.
import type { Language, Term, TermTranslation } from "./cms";
import { termPath } from "./paths";

export type TermVersion = { lang: string; href: string; current: boolean };

// The archive in each active language, in the site's language order. Terms in
// languages the site does not serve are dropped, and so are translations with
// no published entries: the sitemap leaves those out as thin pages.
export function termVersions(term: Pick<Term, "taxonomy" | "lang" | "slug">, translations: Pick<TermTranslation, "lang" | "slug" | "count">[], langs: Language[]): TermVersion[] {
  const order = new Map(langs.map((lang, index) => [lang.code, index]));
  return [term, ...translations.filter((translation) => (translation.count ?? 0) > 0)]
    .filter((version) => order.has(version.lang))
    .sort((a, b) => order.get(a.lang)! - order.get(b.lang)!)
    .map((version) => ({
      lang: version.lang,
      href: termPath({ taxonomy: term.taxonomy, slug: version.slug, lang: version.lang }, langs),
      current: version.lang === term.lang,
    }));
}
