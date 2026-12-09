import { expect, test } from "bun:test";
import type { Entry, Language, SiteSettings } from "./cms";
import { fallbackEntryPaths, fallbackLanguage, findShown, shownIn } from "./fallback";

const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
];

function entry(type: Entry["type"], lang: string, slug: string, group: string): Entry {
  return { id: `${lang}-${slug}`, type, slug, lang, translation_group: group, title: slug, body: [], seo: {}, updated_at: "2026-01-02T03:04:05Z" };
}

const all = [
  entry("post", "en", "only-english", "g1"),
  entry("post", "en", "hello", "g2"),
  entry("post", "de", "hallo", "g2"),
  entry("page", "en", "about", "g3"),
  entry("page", "de", "about", "g4"),
  entry("page", "en", "contact", "g5"),
];

const hide: SiteSettings = { languages: {}, language_fallback: { post: "hide", page: "hide" } };
const posts: SiteSettings = { languages: {}, language_fallback: { post: "default", page: "hide" } };
const both: SiteSettings = { languages: {}, language_fallback: { post: "default", page: "default" } };

const ids = (entries: Entry[]) => entries.map((item) => item.id);

test("hide keeps each language to its own entries", () => {
  expect(ids(shownIn(all, "post", "de", langs, hide))).toEqual(["de-hallo"]);
  expect(fallbackLanguage("de", "post", langs, hide)).toBeUndefined();
  expect(findShown(all, { type: "post", lang: "de", slug: "only-english" }, langs, hide)).toBeUndefined();
});

test("default borrows only the default-language entries a language has no translation of", () => {
  expect(ids(shownIn(all, "post", "de", langs, posts))).toEqual(["en-only-english", "de-hallo"]);
  expect(ids(shownIn(all, "page", "de", langs, posts))).toEqual(["de-about"]);
  expect(fallbackLanguage("de", "post", langs, posts)).toBe("en");
  expect(fallbackLanguage("en", "post", langs, posts)).toBeUndefined();
  expect(findShown(all, { type: "post", lang: "de", slug: "only-english" }, langs, posts)?.id).toBe("en-only-english");
  expect(findShown(all, { type: "post", lang: "de", slug: "hello" }, langs, posts)).toBeUndefined();
});

test("a language's own entry wins over a borrowed one at the same address", () => {
  expect(findShown(all, { type: "page", lang: "de", slug: "about" }, langs, both)?.id).toBe("de-about");
});

test("fallbackEntryPaths adds the borrowed addresses no entry owns", () => {
  expect(fallbackEntryPaths(all, langs, hide)).toEqual([]);
  expect(fallbackEntryPaths(all, langs, both).map(({ path }) => path)).toEqual(["/de/blog/only-english/", "/de/contact/"]);
});
