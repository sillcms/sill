import { expect, test } from "bun:test";
import type { Entry } from "./cms";
import { socialTags } from "./social";

const site = new URL("https://example.com");
const base: Entry = {
  id: "entry-1",
  type: "post",
  slug: "hello",
  lang: "en",
  translation_group: "group-1",
  title: "Hello",
  body: [],
  seo: { description: "A greeting", og_image: "/media/hello.jpg" },
  updated_at: "2026-01-01T00:00:00Z",
};
const input = { site, siteName: "Example", title: "Hello", canonical: "https://example.com/hello" };
const lookup = (tags: ReturnType<typeof socialTags>, key: string) => tags.filter((t) => t.key === key).map((t) => t.content);

test("an entry with an image gets a large card and absolute image URLs", () => {
  const tags = socialTags({ ...input, entry: base, translationLangs: ["en"] });
  expect(lookup(tags, "twitter:card")).toEqual(["summary_large_image"]);
  expect(lookup(tags, "og:image")).toEqual(["https://example.com/media/hello.jpg"]);
  expect(lookup(tags, "twitter:image")).toEqual(["https://example.com/media/hello.jpg"]);
  expect(lookup(tags, "twitter:title")).toEqual(["Hello"]);
  expect(lookup(tags, "twitter:description")).toEqual(["A greeting"]);
  expect(lookup(tags, "og:site_name")).toEqual(["Example"]);
  expect(lookup(tags, "og:type")).toEqual(["article"]);
  expect(tags.find((t) => t.key === "twitter:card")?.attr).toBe("name");
  expect(tags.find((t) => t.key === "og:image")?.attr).toBe("property");
});


test("a static export writes an API media image in social metadata on the site origin", () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    const entry = { ...base, seo: { og_image: "http://localhost:4321/media/hello.jpg" } };
    const tags = socialTags({ ...input, entry, translationLangs: ["en"] });
    expect(lookup(tags, "og:image")).toEqual(["https://example.com/media/hello.jpg"]);
    expect(lookup(tags, "twitter:image")).toEqual(["https://example.com/media/hello.jpg"]);
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
});

test("an entry without an image gets a summary card and no image tags", () => {
  const entry: Entry = { ...base, type: "page", seo: {} };
  const tags = socialTags({ ...input, entry, translationLangs: [] });
  expect(lookup(tags, "twitter:card")).toEqual(["summary"]);
  expect(lookup(tags, "twitter:image")).toEqual([]);
  expect(lookup(tags, "og:image")).toEqual([]);
  expect(lookup(tags, "twitter:description")).toEqual([]);
  expect(lookup(tags, "og:type")).toEqual(["website"]);
});

test("og:locale uses the entry language and lists each other translation once", () => {
  const entry = { ...base, lang: "pt-BR" };
  const tags = socialTags({ ...input, entry, translationLangs: ["pt-BR", "en", "he", "en"] });
  expect(lookup(tags, "og:locale")).toEqual(["pt_BR"]);
  expect(lookup(tags, "og:locale:alternate")).toEqual(["en_US", "he_IL"]);
});

test("a bare language code gets its default territory and an unmappable code is left out", () => {
  const tags = socialTags({ ...input, entry: { ...base, lang: "de" }, translationLangs: ["de", "en-GB", "xx", "tlh-Latn"] });
  expect(lookup(tags, "og:locale")).toEqual(["de_DE"]);
  expect(lookup(tags, "og:locale:alternate")).toEqual(["en_GB"]);
  const unknown = socialTags({ ...input, entry: { ...base, lang: "xx" }, translationLangs: [] });
  expect(lookup(unknown, "og:locale")).toEqual([]);
});

test("twitter:site appears only when a handle is configured and always starts with @", () => {
  expect(lookup(socialTags({ ...input, entry: base, translationLangs: [] }), "twitter:site")).toEqual([]);
  expect(lookup(socialTags({ ...input, entry: base, translationLangs: [], twitterHandle: " " }), "twitter:site")).toEqual([]);
  expect(lookup(socialTags({ ...input, entry: base, translationLangs: [], twitterHandle: "gocms" }), "twitter:site")).toEqual(["@gocms"]);
  expect(lookup(socialTags({ ...input, entry: base, translationLangs: [], twitterHandle: "@gocms" }), "twitter:site")).toEqual(["@gocms"]);
});
