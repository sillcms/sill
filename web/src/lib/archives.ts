// The archive addresses a static build writes. The API's importer refuses
// redirects at the same addresses; web/test/site-paths.json pins both.
import type { Language, SiteSettings, Term } from "./cms";
import { shownIn, type ListedEntry } from "./fallback";
import { pageCount, pagedPath } from "./pagination";
import { blogPath, termPath } from "./paths";

export type ListedTerm = Pick<Term, "taxonomy" | "slug" | "lang" | "count">;

function listPages(base: string, total: number): { path: string; page: number }[] {
  return Array.from({ length: pageCount(total) }, (_, index) => ({ path: pagedPath(base, index + 1), page: index + 1 }));
}

export function staticBlogPages(all: ListedEntry[], langs: Language[], settings: SiteSettings | undefined) {
  return langs.flatMap(({ code }) =>
    listPages(blogPath(code, langs), shownIn(all, "post", code, langs, settings).length).map((item) => ({ ...item, lang: code })),
  );
}

export function staticTermPages<T extends ListedTerm>(terms: T[], langs: Language[]) {
  return terms
    .filter((term) => langs.some((lang) => lang.code === term.lang))
    .flatMap((term) => listPages(termPath(term, langs), term.count ?? 0).map((item) => ({ ...item, term })));
}
