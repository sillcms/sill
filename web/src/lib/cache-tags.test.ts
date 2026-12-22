import { expect, test } from "bun:test";
import { cacheTagsHeader, coverCacheTags, entryCacheTags, listCacheTags, mediaCacheTags, shareImageCacheTags, siteCacheTags, termCacheTags } from "./cache-tags";

test("shareImageCacheTags tags the default share image only on pages that show it", () => {
  const share = "/media/0f8fad5b-d9cb-469f-a165-70867728950e.png";
  expect(shareImageCacheTags({ seo: {} }, share)).toEqual(["media:0f8fad5b-d9cb-469f-a165-70867728950e"]);
  expect(shareImageCacheTags({ seo: { og_image: "/media/own.png" } }, share)).toEqual([]);
  expect(shareImageCacheTags({ seo: {} }, undefined)).toEqual([]);
  const cover = { id: "c", url: "https://example.test/media/c.png", mime: "image/png", alt: "" };
  expect(shareImageCacheTags({ seo: {}, cover }, share)).toEqual([]);
});

test("entryCacheTags tags the cover so changing its alt text purges the page", () => {
  const cover = { id: "c", url: "https://example.test/media/2026/12/123e4567-e89b-42d3-a456-426614174000.png", mime: "image/png", alt: "" };
  expect(entryCacheTags({ id: "entry-1", translation_group: "group-1", lang: "en", cover })).toContain("media:123e4567-e89b-42d3-a456-426614174000");
});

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

test("entryCacheTags tags media whose text can change the page", () => {
  const body = [
    { _type: "image", src: "/media/2026/12/123e4567-e89b-42d3-a456-426614174000.png" },
    { _type: "image", src: "/media/2026/12/123e4567-e89b-42d3-a456-426614174000.png" },
    { _type: "image", src: "/media/not-a-uuid.png" },
  ];
  expect(entryCacheTags({ id: "entry-1", translation_group: "group-1", lang: "en", body })).toContain("media:123e4567-e89b-42d3-a456-426614174000");
  expect(mediaCacheTags(body)).toEqual(["media:123e4567-e89b-42d3-a456-426614174000"]);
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

test("coverCacheTags tags each listed cover so a focal point edit purges the list", () => {
  const cover = (id: string) => ({ id, url: `https://example.test/media/2026/12/${id}.webp`, mime: "image/webp", alt: "" });
  const a = "123e4567-e89b-42d3-a456-426614174000";
  const b = "0f8fad5b-d9cb-469f-a165-70867728950e";
  expect(coverCacheTags([{ cover: cover(a) }, {}, { cover: null }, { cover: cover(b) }, { cover: cover(a) }])).toEqual([
    `media:${a}`,
    `media:${b}`,
  ]);
  expect(coverCacheTags([])).toEqual([]);
});

test("mediaCacheTags finds images inside page sections", () => {
  const hero = "123e4567-e89b-42d3-a456-426614174000";
  const photo = "0f8fad5b-d9cb-469f-a165-70867728950e";
  const card = "11111111-2222-4333-8444-555555555555";
  const logo = "22222222-3333-4444-8555-666666666666";
  const column = "33333333-4444-4555-8666-777777777777";
  const ids = [hero, photo, card, logo, column];
  const src = (id: string) => `/media/2026/12/${id}.png`;
  const body = [
    { _type: "sectionHero", image: { src: src(hero) } },
    { _type: "sectionQuote", photo: { src: src(photo) } },
    { _type: "sectionCards", cards: [{ image: { src: src(card) } }] },
    { _type: "sectionLogos", logos: [{ src: src(logo) }] },
    { _type: "sectionColumns", columns: [{ blocks: [{ _type: "image", src: src(column) }] }] },
  ];
  expect(mediaCacheTags(body)).toEqual(ids.map((id) => `media:${id}`));
});
