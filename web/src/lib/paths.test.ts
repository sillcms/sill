import { expect, test } from "bun:test";
import type { Language } from "./cms";
import { modelWithEvent, pagelessTypeModel } from "../../test/content-model";
import { blogPath, entryListPath, entryPath, homePath, searchPath, staticEntryPaths } from "./paths";

const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
  { code: "he", url_prefix: "he", is_default: false, direction: "rtl" },
];

test("entryPath gives the default language home page the root URL", () => {
  expect(entryPath({ type: "page", slug: "home", lang: "en" }, langs, undefined)).toBe("/");
});

test("entryPath prefixes non-default language homes", () => {
  expect(entryPath({ type: "page", slug: "home", lang: "de" }, langs, undefined)).toBe("/de/");
  expect(homePath("he", langs)).toBe("/he/");
});

test("entryPath puts posts under the language blog prefix", () => {
  expect(entryPath({ type: "post", slug: "hello-world", lang: "en" }, langs, undefined)).toBe("/blog/hello-world/");
  expect(entryPath({ type: "post", slug: "hallo", lang: "de" }, langs, undefined)).toBe("/de/blog/hallo/");
  expect(blogPath("de", langs)).toBe("/de/blog/");
});

test("entryPath uses the page slug for non-home pages", () => {
  expect(entryPath({ type: "page", slug: "about", lang: "en" }, langs, undefined)).toBe("/about/");
  expect(entryPath({ type: "page", slug: "ueber-uns", lang: "de" }, langs, undefined)).toBe("/de/ueber-uns/");
});

test("entryPath uses a declared type's URL pattern and list path", () => {
  const model = modelWithEvent();
  expect(entryPath({ type: "event", slug: "launch", lang: "en" }, langs, undefined, model)).toBe("/events/launch/");
  expect(entryPath({ type: "event", slug: "launch", lang: "de" }, langs, undefined, model)).toBe("/de/events/launch/");
  expect(entryListPath("event", "de", langs, model)).toBe("/de/events/");
  expect(staticEntryPaths([{ type: "event", slug: "launch", lang: "en" }], langs, undefined, model).map(({ path }) => path)).toEqual(["/events/launch/"]);
});

test("an entry whose type has no pages, or is not declared, has no address", () => {
  const talk = { type: "talk", slug: "keynote", lang: "en" };
  expect(entryPath(talk, langs, undefined, modelWithEvent())).toBe("");
  expect(entryPath({ ...talk, type: "event" }, langs, undefined, pagelessTypeModel())).toBe("");
  expect(staticEntryPaths([talk, { ...talk, type: "event" }], langs, undefined, pagelessTypeModel())).toEqual([]);
});

test("searchPath prefixes only non-default languages", () => {
  expect(searchPath("en", langs)).toBe("/search/");
  expect(searchPath("de", langs)).toBe("/de/search/");
  expect(searchPath("he", langs)).toBe("/he/search/");
});

const startHome = { languages: { de: { home: { type: "page" as const, slug: "start" } } } };

test("entryPath gives a configured home its language root", () => {
  expect(entryPath({ type: "page", slug: "start", lang: "de" }, langs, startHome)).toBe("/de/");
  expect(entryPath({ type: "page", slug: "start", lang: "en" }, langs, startHome)).toBe("/start/");
});

test("static paths omit a configured home's own address and the replaced home page", () => {
  const entries = [
    { type: "page" as const, slug: "start", lang: "de" },
    { type: "page" as const, slug: "home", lang: "de" },
    { type: "page" as const, slug: "home", lang: "en" },
    { type: "page" as const, slug: "about", lang: "de" },
  ];
  expect(staticEntryPaths(entries, langs, startHome).map(({ path }) => path)).toEqual(["/de/", "/", "/de/about/"]);
  expect(staticEntryPaths(entries, langs, undefined).map(({ path }) => path)).toEqual(["/de/start/", "/de/", "/", "/de/about/"]);
});
