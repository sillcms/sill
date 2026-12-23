// Page numbers for the blog index and term archives. Kept free of Astro APIs
// so Bun tests can exercise them directly.

// WordPress's default posts_per_page, which the ported sites already use. Each
// listed entry carries its full body, so a small page keeps responses light.
export const PAGE_SIZE = 10;

export type PageVersion = { lang: string; href: string; current: boolean };

// Page 1 is the list's own path; later pages live under page/<n>/.
export function pagedPath(basePath: string, page: number): string {
  return page <= 1 ? basePath : `${basePath}page/${page}/`;
}

export function pageCount(total: number): number {
  return Math.max(1, Math.ceil(total / PAGE_SIZE));
}

export function pageExists(page: number, total: number): boolean {
  return page <= pageCount(total);
}

export function pageOffset(page: number): number {
  return (page - 1) * PAGE_SIZE;
}

export function pageSlice<T>(items: T[], page: number): T[] {
  return items.slice(pageOffset(page), pageOffset(page) + PAGE_SIZE);
}

export function pageNeighbours(basePath: string, page: number, total: number): { prev?: string | undefined; next?: string | undefined } {
  return {
    prev: page > 1 ? pagedPath(basePath, page - 1) : undefined,
    next: page < pageCount(total) ? pagedPath(basePath, page + 1) : undefined,
  };
}

// Each language version points at the same page number when that language has
// it, and at its first page otherwise.
export function pagedVersions(versions: PageVersion[], counts: Record<string, number>, page: number): PageVersion[] {
  return versions.map((version) => ({
    ...version,
    href: page <= pageCount(counts[version.lang] ?? 0) ? pagedPath(version.href, page) : version.href,
  }));
}

export type ListAlternate = { hreflang: string; href: string };

// hreflang links for one page of a list: every language version, plus
// x-default at the default language's version.
export function listAlternates(versions: PageVersion[], defaultLang: string | undefined): ListAlternate[] {
  const links = versions.map((version) => ({ hreflang: version.lang, href: version.href }));
  const fallback = versions.find((version) => version.lang === defaultLang);
  return fallback ? [...links, { hreflang: "x-default", href: fallback.href }] : links;
}
