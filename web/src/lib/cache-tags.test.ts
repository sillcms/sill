import { expect, test } from "bun:test";
import { cacheTagsHeader, entryCacheTags, listCacheTags, siteCacheTags, termCacheTags } from "./cache-tags";

test("entryCacheTags follows the front-door contract", () => {
  expect(entryCacheTags({ id: "entry-1", translation_group: "group-1", lang: "en" })).toEqual([
    "entry:entry-1",
    "group:group-1",
    "lang:en",
    "site",
  ]);
});

test("entryCacheTags tags the entry's terms so renaming one purges the page", () => {
  expect(entryCacheTags({ id: "entry-1", translation_group: "group-1", lang: "en" }, [{ id: "term-1" }, { id: "term-2" }])).toEqual([
    "entry:entry-1",
    "group:group-1",
    "lang:en",
    "site",
    "term:term-1",
    "term:term-2",
  ]);
});

test("listCacheTags includes the typed language list and site tags", () => {
  expect(listCacheTags("post", "de")).toEqual(["list:post:de", "lang:de", "site"]);
  expect(siteCacheTags()).toEqual(["site"]);
});

test("cacheTagsHeader comma-separates unique tags", () => {
  expect(cacheTagsHeader(["site", "lang:en", "site"])).toBe("site, lang:en");
});

test("termCacheTags covers the term, its translations and the post list", () => {
  expect(termCacheTags({ id: "term-1", lang: "de" }, [{ id: "term-2" }])).toEqual([
    "term:term-1",
    "term:term-2",
    "list:post:de",
    "lang:de",
    "site",
  ]);
});
