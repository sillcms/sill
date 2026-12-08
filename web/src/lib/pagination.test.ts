import { expect, test } from "bun:test";
import type { Language } from "./cms";
import { PAGE_SIZE, listAlternates, pageCount, pageNeighbours, pagedPath, pagedVersions, pageSlice } from "./pagination";
import { blogPath } from "./paths";
import { blogIndexAlternates } from "./sitemap";

test("page 1 is the list path and later pages sit under page/<n>/", () => {
  expect(pagedPath("/blog/", 1)).toBe("/blog/");
  expect(pagedPath("/de/category/news/", 3)).toBe("/de/category/news/page/3/");
});

test("counts pages, with one page for an empty list", () => {
  expect(pageCount(0)).toBe(1);
  expect(pageCount(PAGE_SIZE)).toBe(1);
  expect(pageCount(PAGE_SIZE + 1)).toBe(2);
});

test("slices the items for a page", () => {
  const items = Array.from({ length: PAGE_SIZE * 2 + 3 }, (_, i) => i);
  expect(pageSlice(items, 1)).toEqual(items.slice(0, PAGE_SIZE));
  expect(pageSlice(items, 3)).toEqual([PAGE_SIZE * 2, PAGE_SIZE * 2 + 1, PAGE_SIZE * 2 + 2]);
  expect(pageSlice(items, 4)).toEqual([]);
});

test("links to the neighbouring pages that exist", () => {
  const total = PAGE_SIZE * 2 + 1;
  expect(pageNeighbours("/blog/", 1, total)).toEqual({ prev: undefined, next: "/blog/page/2/" });
  expect(pageNeighbours("/blog/", 2, total)).toEqual({ prev: "/blog/", next: "/blog/page/3/" });
  expect(pageNeighbours("/blog/", 3, total)).toEqual({ prev: "/blog/page/2/", next: undefined });
});

test("alternates keep the page number only where that language has it", () => {
  const versions = [
    { lang: "en", href: "/blog/", current: true },
    { lang: "de", href: "/de/blog/", current: false },
    { lang: "he", href: "/he/blog/", current: false },
  ];
  const counts = { en: PAGE_SIZE * 2 + 1, de: PAGE_SIZE + 1 };
  expect(pagedVersions(versions, counts, 2).map((v) => v.href)).toEqual(["/blog/page/2/", "/de/blog/page/2/", "/he/blog/"]);
  expect(pagedVersions(versions, counts, 3).map((v) => v.href)).toEqual(["/blog/page/3/", "/de/blog/", "/he/blog/"]);
  expect(pagedVersions(versions, counts, 1).map((v) => v.href)).toEqual(["/blog/", "/de/blog/", "/he/blog/"]);
});

const blogLangs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
];
const blogVersions = blogLangs.map((lang) => ({ lang: lang.code, href: blogPath(lang.code, blogLangs), current: lang.code === "en" }));

test("page 1 of the blog offers the same alternates as the sitemap", () => {
  const site = "https://example.test";
  const head = listAlternates(pagedVersions(blogVersions, { en: 3, de: 0 }, 1), "en").map((link) => ({ ...link, href: new URL(link.href, site).href }));
  expect(head).toEqual(blogIndexAlternates(blogLangs, site));
});

test("a later blog page falls back to page 1 of a language with fewer posts, and x-default follows the default language", () => {
  expect(listAlternates(pagedVersions(blogVersions, { en: PAGE_SIZE + 1, de: 2 }, 2), "en")).toEqual([
    { hreflang: "en", href: "/blog/page/2/" },
    { hreflang: "de", href: "/de/blog/" },
    { hreflang: "x-default", href: "/blog/page/2/" },
  ]);
});
