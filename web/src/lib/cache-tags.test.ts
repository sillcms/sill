import { expect, test } from "bun:test";
import { cacheTagsHeader, entryImageCacheTags, entryCacheTags, listCacheTags, mediaCacheTags, shareImageCacheTags, siteCacheTags, termCacheTags } from "./cache-tags";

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

test("an entry's own share image tags its page and the lists that can draw it", () => {
  const id = "0f8fad5b-d9cb-469f-a165-70867728950e";
  const seo = { og_image: `https://example.test/media/2026/12/${id}.png` };
  expect(entryCacheTags({ id: "entry-1", translation_group: "group-1", lang: "en", seo })).toContain(`media:${id}`);
  expect(entryImageCacheTags([{ seo }, { seo: {} }])).toEqual([`media:${id}`]);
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

test("entryImageCacheTags tags each listed cover so a focal point edit purges the list", () => {
  const cover = (id: string) => ({ id, url: `https://example.test/media/2026/12/${id}.webp`, mime: "image/webp", alt: "" });
  const a = "123e4567-e89b-42d3-a456-426614174000";
  const b = "0f8fad5b-d9cb-469f-a165-70867728950e";
  expect(entryImageCacheTags([{ cover: cover(a) }, {}, { cover: null }, { cover: cover(b) }, { cover: cover(a) }])).toEqual([
    `media:${a}`,
    `media:${b}`,
  ]);
  expect(entryImageCacheTags([])).toEqual([]);
});

test("a share image is tagged on lists and on the entry's page, with or without a cover", () => {
  const share = "123e4567-e89b-42d3-a456-426614174000";
  const coverID = "0f8fad5b-d9cb-469f-a165-70867728950e";
  const cover = { id: coverID, url: `/media/2026/12/${coverID}.png`, mime: "image/png", alt: "" };
  const seo = { og_image: `https://example.test/media/2026/12/${share}.png` };
  expect(entryImageCacheTags([{ seo }, { seo, cover }, { seo: { og_image: "https://cdn.example.test/a.png" } }])).toEqual([`media:${share}`, `media:${coverID}`]);
  expect(entryCacheTags({ id: "entry-1", translation_group: "group-1", lang: "en", seo })).toContain(`media:${share}`);
});

test("mediaCacheTags finds only the image fields page sections render", () => {
  const hero = "123e4567-e89b-42d3-a456-426614174000";
  const photo = "0f8fad5b-d9cb-469f-a165-70867728950e";
  const card = "11111111-2222-4333-8444-555555555555";
  const logo = "22222222-3333-4444-8555-666666666666";
  const column = "33333333-4444-4555-8666-777777777777";
  const ignored = "44444444-5555-4666-8777-888888888888";
  const ids = [hero, photo, card, logo, column];
  const src = (id: string) => `/media/2026/12/${id}.png`;
  const body = [
    { _type: "sectionHero", heading: "Hero", image: { src: src(hero), thumbnail: { src: src(ignored) } }, settings: { src: src(ignored) } },
    { _type: "sectionQuote", quote: "Quote", photo: { src: src(photo) } },
    { _type: "sectionCards", cards: [{ title: "Card", image: { src: src(card) }, imageMeta: { src: src(ignored) } }, { image: { src: src(ignored) } }] },
    { _type: "sectionLogos", logos: [{ src: src(logo), thumbnail: { src: src(ignored) } }] },
    { _type: "sectionColumns", columns: [{ blocks: [{ _type: "image", src: src(column), metadata: { src: src(ignored) } }] }] },
    { _type: "sectionFuture", image: { src: src(ignored) }, logos: [{ src: src(ignored) }] },
    { _type: "sectionHero", heading: "Hidden", image: { src: src(ignored) }, settings: { hidden: true } },
    { _type: "sectionQuote", photo: { src: src(ignored) } },
  ];
  expect(mediaCacheTags(body)).toEqual(ids.map((id) => `media:${id}`));
});
