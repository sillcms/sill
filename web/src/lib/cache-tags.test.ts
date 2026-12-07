import { expect, test } from "bun:test";
import { cacheTagsHeader, entryCacheTags, listCacheTags, siteCacheTags } from "./cache-tags";

test("entryCacheTags follows the front-door contract", () => {
  expect(entryCacheTags({ id: "entry-1", translation_group: "group-1", lang: "en" })).toEqual([
    "entry:entry-1",
    "group:group-1",
    "lang:en",
    "site",
  ]);
});

test("listCacheTags includes the typed language list and site tags", () => {
  expect(listCacheTags("post", "de")).toEqual(["list:post:de", "lang:de", "site"]);
  expect(siteCacheTags()).toEqual(["site"]);
});

test("cacheTagsHeader comma-separates unique tags", () => {
  expect(cacheTagsHeader(["site", "lang:en", "site"])).toBe("site, lang:en");
});
