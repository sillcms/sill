import { expect, test } from "bun:test";
import type { Language } from "./cms";
import { blogPath, entryPath, homePath } from "./paths";

const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
  { code: "he", url_prefix: "he", is_default: false, direction: "rtl" },
];

test("entryPath gives the default language home page the root URL", () => {
  expect(entryPath({ type: "page", slug: "home", lang: "en" }, langs)).toBe("/");
});

test("entryPath prefixes non-default language homes", () => {
  expect(entryPath({ type: "page", slug: "home", lang: "de" }, langs)).toBe("/de/");
  expect(homePath("he", langs)).toBe("/he/");
});

test("entryPath puts posts under the language blog prefix", () => {
  expect(entryPath({ type: "post", slug: "hello-world", lang: "en" }, langs)).toBe("/blog/hello-world/");
  expect(entryPath({ type: "post", slug: "hallo", lang: "de" }, langs)).toBe("/de/blog/hallo/");
  expect(blogPath("de", langs)).toBe("/de/blog/");
});

test("entryPath uses the page slug for non-home pages", () => {
  expect(entryPath({ type: "page", slug: "about", lang: "en" }, langs)).toBe("/about/");
  expect(entryPath({ type: "page", slug: "ueber-uns", lang: "de" }, langs)).toBe("/de/ueber-uns/");
});
