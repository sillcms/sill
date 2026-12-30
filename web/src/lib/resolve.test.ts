import { expect, test } from "bun:test";
import type { Language } from "./cms";
import { modelWithEvent, modelWithTopic } from "../../test/content-model";
import { redirectResponse, resolveRequestPath } from "./resolve";

const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
  { code: "he", url_prefix: "he", is_default: false, direction: "rtl" },
];

test("resolves default and prefixed home pages", () => {
  expect(resolveRequestPath("/", langs)).toEqual({ kind: "entry", type: "page", lang: "en", slug: "home" });
  expect(resolveRequestPath("/de/", langs)).toEqual({ kind: "entry", type: "page", lang: "de", slug: "home" });
  expect(resolveRequestPath("/he", langs)).toEqual({ kind: "entry", type: "page", lang: "he", slug: "home" });
});

test("resolves a language root to the home entry from the settings", () => {
  const settings = { languages: { de: { home: { type: "page" as const, slug: "start" } } } };
  expect(resolveRequestPath("/de/", langs, settings)).toEqual({ kind: "entry", type: "page", lang: "de", slug: "start" });
  expect(resolveRequestPath("/", langs, settings)).toEqual({ kind: "entry", type: "page", lang: "en", slug: "home" });
});

test("redirects a configured home's own address to its language root", () => {
  const settings = {
    languages: {
      de: { home: { type: "page" as const, slug: "start" } },
      en: { home: { type: "post" as const, slug: "welcome" } },
    },
  };
  expect(resolveRequestPath("/de/start/", langs, settings)).toEqual({ kind: "redirect", location: "/de/" });
  expect(resolveRequestPath("/blog/welcome/", langs, settings)).toEqual({ kind: "redirect", location: "/" });
  expect(resolveRequestPath("/start/", langs, settings)).toEqual({ kind: "entry", type: "page", lang: "en", slug: "start" });
  expect(resolveRequestPath("/home/", langs)).toEqual({ kind: "entry", type: "page", lang: "en", slug: "home" });
});

test("resolves language blog indexes", () => {
  expect(resolveRequestPath("/blog/", langs)).toEqual({ kind: "archive", type: "post", lang: "en", page: 1 });
  expect(resolveRequestPath("/de/blog/", langs)).toEqual({ kind: "archive", type: "post", lang: "de", page: 1 });
});

test("resolves a declared type's entries and list from its URL pattern", () => {
  const model = modelWithEvent();
  expect(resolveRequestPath("/events/launch/", langs, undefined, model)).toEqual({ kind: "entry", type: "event", lang: "en", slug: "launch" });
  expect(resolveRequestPath("/de/events/launch/", langs, undefined, model)).toEqual({ kind: "entry", type: "event", lang: "de", slug: "launch" });
  expect(resolveRequestPath("/events/", langs, undefined, model)).toEqual({ kind: "archive", type: "event", lang: "en", page: 1 });
  expect(resolveRequestPath("/events/page/2/", langs, undefined, model)).toEqual({ kind: "archive", type: "event", lang: "en", page: 2 });
  expect(resolveRequestPath("/de/events/page/1/", langs, undefined, model)).toEqual({ kind: "redirect", location: "/de/events/" });
});

test("resolves search pages per language", () => {
  expect(resolveRequestPath("/search/", langs)).toEqual({ kind: "search", lang: "en" });
  expect(resolveRequestPath("/de/search/", langs)).toEqual({ kind: "search", lang: "de" });
  expect(resolveRequestPath("/he/search", langs)).toEqual({ kind: "search", lang: "he" });
});

test("resolves posts and pages to exact public API lookups", () => {
  expect(resolveRequestPath("/blog/hello-world/", langs)).toEqual({ kind: "entry", type: "post", lang: "en", slug: "hello-world" });
  expect(resolveRequestPath("/he/blog/shalom/", langs)).toEqual({ kind: "entry", type: "post", lang: "he", slug: "shalom" });
  expect(resolveRequestPath("/about/", langs)).toEqual({ kind: "entry", type: "page", lang: "en", slug: "about" });
  expect(resolveRequestPath("/de/ueber-uns/", langs)).toEqual({ kind: "entry", type: "page", lang: "de", slug: "ueber-uns" });
});

test("rejects paths that cannot be entries", () => {
  expect(resolveRequestPath("/blog/a/b/", langs)).toEqual({ kind: "not-found" });
  expect(resolveRequestPath("/de/blog/Bad/", langs)).toEqual({ kind: "redirect", location: "/de/blog/bad/", spelling: true });
  expect(resolveRequestPath("/unknown/deep/path/", langs)).toEqual({ kind: "not-found" });
});

test("resolves category and tag archives per language", () => {
  expect(resolveRequestPath("/category/news/", langs)).toEqual({ kind: "term", taxonomy: "category", lang: "en", slug: "news", page: 1 });
  expect(resolveRequestPath("/de/tag/go-lang/", langs)).toEqual({ kind: "term", taxonomy: "tag", lang: "de", slug: "go-lang", page: 1 });
  expect(resolveRequestPath("/category/", langs)).toEqual({ kind: "entry", type: "page", lang: "en", slug: "category" });
  expect(resolveRequestPath("/tag/Bad_Slug/", langs)).toEqual({ kind: "not-found" });
  expect(resolveRequestPath("/tag/Bad/", langs)).toEqual({ kind: "redirect", location: "/tag/bad/", spelling: true });
  expect(resolveRequestPath("/category/a/b/", langs)).toEqual({ kind: "not-found" });
});

test("resolves later pages of the blog index and term archives", () => {
  expect(resolveRequestPath("/blog/page/2/", langs)).toEqual({ kind: "archive", type: "post", lang: "en", page: 2 });
  expect(resolveRequestPath("/de/blog/page/12/", langs)).toEqual({ kind: "archive", type: "post", lang: "de", page: 12 });
  expect(resolveRequestPath("/category/news/page/3/", langs)).toEqual({ kind: "term", taxonomy: "category", lang: "en", slug: "news", page: 3 });
  expect(resolveRequestPath("/he/tag/go/page/2/", langs)).toEqual({ kind: "term", taxonomy: "tag", lang: "he", slug: "go", page: 2 });
  expect(resolveRequestPath("/blog/page/", langs)).toEqual({ kind: "entry", type: "post", lang: "en", slug: "page" });
});

test("sends page 1 back to the list's own path", () => {
  expect(resolveRequestPath("/blog/page/1/", langs)).toEqual({ kind: "redirect", location: "/blog/" });
  expect(resolveRequestPath("/de/blog/page/1/", langs)).toEqual({ kind: "redirect", location: "/de/blog/" });
  expect(resolveRequestPath("/de/category/news/page/1/", langs)).toEqual({ kind: "redirect", location: "/de/category/news/" });
});

test("rejects page numbers that are not canonical", () => {
  for (const path of ["/blog/page/0/", "/blog/page/02/", "/blog/page/x/", "/blog/page/-1/", "/blog/page/1234567/", "/blog/page/99999999999999999999/", "/blog/pages/2/", "/category/news/page/01/", "/category/news/page/99999999999999999999/", "/category/news/page/2/3/"]) {
    expect(resolveRequestPath(path, langs)).toEqual({ kind: "not-found" });
  }
});

test("resolves a declared taxonomy's archives from its URL pattern", () => {
  const resolve = (path: string) => resolveRequestPath(path, langs, undefined, modelWithTopic());
  expect(resolve("/topics/climate/")).toEqual({ kind: "term", taxonomy: "topic", lang: "en", slug: "climate", page: 1 });
  expect(resolve("/de/topics/klima/page/2/")).toEqual({ kind: "term", taxonomy: "topic", lang: "de", slug: "klima", page: 2 });
  expect(resolve("/de/topics/klima/page/1/")).toEqual({ kind: "redirect", location: "/de/topics/klima/" });
  expect(resolve("/topics/climate/page/01/")).toEqual({ kind: "not-found" });
  expect(resolve("/topics/Climate/")).toEqual({ kind: "redirect", location: "/topics/climate/", spelling: true });
  // The address above the archives belongs to a page.
  expect(resolve("/topics/")).toEqual({ kind: "entry", type: "page", lang: "en", slug: "topics" });
  expect(resolve("/category/news/")).toEqual({ kind: "term", taxonomy: "category", lang: "en", slug: "news", page: 1 });
});

test("a taxonomy has no archives at its key, without a URL pattern or undeclared", () => {
  for (const path of ["/topic/climate/", "/series/part-one/"]) expect(resolveRequestPath(path, langs, undefined, modelWithTopic())).toEqual({ kind: "not-found" });
  expect(resolveRequestPath("/topics/climate/", langs, undefined, modelWithEvent())).toEqual({ kind: "not-found" });
});

test("resolves encoded and raw Unicode slugs to the decoded slug", () => {
  const encoded = "/blog/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1/";
  expect(resolveRequestPath(encoded, langs)).toEqual({ kind: "entry", type: "post", lang: "en", slug: "معلومات-الزوار" });
  expect(resolveRequestPath("/blog/معلومات-الزوار/", langs)).toEqual({ kind: "entry", type: "post", lang: "en", slug: "معلومات-الزوار" });
  expect(resolveRequestPath("/he/blog/שלום-עולם/", langs)).toEqual({ kind: "entry", type: "post", lang: "he", slug: "שלום-עולם" });
  expect(resolveRequestPath("/tag/معلومات/", langs)).toEqual({ kind: "term", taxonomy: "tag", lang: "en", slug: "معلومات", page: 1 });
});

test("pagination is validated before a slug spelling redirect and kept in it", () => {
  expect(resolveRequestPath("/tag/CAFÉ/page/2/", langs)).toEqual({ kind: "redirect", location: "/tag/caf%C3%A9/page/2/", spelling: true });
  expect(resolveRequestPath("/tag/CAFÉ/page/1/", langs)).toEqual({ kind: "redirect", location: "/tag/caf%C3%A9/", spelling: true });
  for (const path of ["/tag/CAFÉ/page/0/", "/tag/CAFÉ/page/01/", "/tag/CAFÉ/page/x/"]) {
    expect(resolveRequestPath(path, langs)).toEqual({ kind: "not-found" });
  }
});

test("another spelling of a nested entry address keeps its pattern in the redirect", () => {
  const model = modelWithEvent();
  const nested = { ...model, types: model.types.map((type) => (type.key === "event" ? { ...type, url_pattern: "/events/guides/{slug}" } : type)) };
  expect(resolveRequestPath("/events/guides/CAFÉ/", langs, undefined, nested)).toEqual({ kind: "redirect", location: "/events/guides/caf%C3%A9/", spelling: true });
});

test("another spelling of an address redirects once to its canonical encoded form", () => {
  // Uppercase, and decomposed Unicode, are spellings of the canonical slug.
  expect(resolveRequestPath("/blog/معلومات-الزوار%2Fbad/", langs)).toEqual({ kind: "not-found" });
  expect(resolveRequestPath("/de/blog/SHALOM/", langs)).toEqual({ kind: "redirect", location: "/de/blog/shalom/", spelling: true });
  const decomposed = "/blog/cafe%CC%81/"; // café as "cafe" + combining acute
  expect(resolveRequestPath(decomposed, langs)).toEqual({ kind: "redirect", location: "/blog/caf%C3%A9/", spelling: true });
  const upperArabic = "/tag/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA/";
  expect(resolveRequestPath(upperArabic, langs)).toEqual({ kind: "term", taxonomy: "tag", lang: "en", slug: "معلومات", page: 1 });
});

test("malformed and doubly escaped paths stay not found", () => {
  expect(resolveRequestPath("/blog/%E0%A4%/", langs)).toEqual({ kind: "not-found" });
  expect(resolveRequestPath("/%2561bout/", langs)).toEqual({ kind: "not-found" });
  expect(resolveRequestPath("/blog/%61bout/", langs)).toEqual({ kind: "entry", type: "post", lang: "en", slug: "about" });
});

test("only a redirect to another address is tagged for the page cache, never a spelling redirect", () => {
  const redirect = (path: string) => {
    const resolution = resolveRequestPath(path, langs);
    if (resolution.kind !== "redirect") throw new Error(`${path} is not a redirect`);
    return redirectResponse(resolution);
  };
  for (const [path, location] of [["/No-Such-Page-1/", "/no-such-page-1/"], ["/tag/Bad/page/2/", "/tag/bad/page/2/"]] as const) {
    const response = redirect(path);
    expect([response.status, response.headers.get("Location"), response.headers.get("X-Cache-Tags")]).toEqual([301, location, null]);
  }
  expect(redirect("/blog/page/1/").headers.get("X-Cache-Tags")).toBe("site");
});
