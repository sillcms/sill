// The archive addresses a static build writes. The API's importer refuses
// redirects at the same addresses; web/test/site-paths.json pins both.
import type { ContentModel, Language, SiteSettings, Term } from "./cms";
import { shownIn, type ListedEntry } from "./fallback";
import { pageCount, pagedPath } from "./pagination";
import { entryListPath, homePath, listableTypes, termPath } from "./paths";

export type ListedTerm = Pick<Term, "taxonomy" | "slug" | "lang" | "count">;

function listPages(base: string, total: number): { path: string; page: number }[] {
  return Array.from({ length: pageCount(total) }, (_, index) => ({ path: pagedPath(base, index + 1), page: index + 1 }));
}

export function staticTypeArchivePages(all: ListedEntry[], langs: Language[], settings: SiteSettings | undefined, model?: ContentModel) {
  return langs.flatMap(({ code }) =>
    listableTypes(model).flatMap(({ key }) =>
      listPages(entryListPath(key, code, langs, model), shownIn(all, key, code, langs, settings).length).map((item) => ({ ...item, type: key, lang: code })),
    ),
  );
}

export function staticTermPages<T extends ListedTerm>(terms: T[], langs: Language[], model?: ContentModel) {
  return terms
    .filter((term) => langs.some((lang) => lang.code === term.lang) && termPath(term, langs, model) !== "")
    .flatMap((term) => listPages(termPath(term, langs, model), term.count ?? 0).map((item) => ({ ...item, term })));
}

// A language root no entry owns has no homepage. When posts have a list
// address, static mode builds that root as the first page of the list.
export function staticHomeFallbackPages(takenHomePaths: ReadonlySet<string>, langs: Language[], model?: ContentModel) {
  return langs.flatMap(({ code }) => {
    const path = homePath(code, langs);
    return !takenHomePaths.has(path) && entryListPath("post", code, langs, model) !== "" ? [{ path, lang: code }] : [];
  });
}
