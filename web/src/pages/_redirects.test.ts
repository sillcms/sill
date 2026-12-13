import { expect, test } from "bun:test";
import type { Language, Redirect, Term } from "../lib/cms";
import { byPrecedence, commentLine, firstPageLines, redirectLine } from "./_redirects";

const redirect = (source_path: string, target: string, status: Redirect["status"] = 301): Redirect => ({
  id: "id",
  source_path,
  target,
  status,
  created_at: "",
  updated_at: "",
});

test("redirectLine writes safe redirects", () => {
  expect(redirectLine(redirect("/old/", "/new/"))).toBe("/old/ /new/ 301");
  expect(redirectLine(redirect("/old/", "https://example.test/x", 302))).toBe("/old/ https://example.test/x 302");
  expect(redirectLine(redirect("/wiki/Special:Random", "/"))).toBe("/wiki/Special:Random / 301");
  expect(redirectLine(redirect("/old/*", "/new/:splat"))).toBe("/old/* /new/:splat 301");
  expect(redirectLine(redirect("/*", "/"))).toBe("/* / 301");
});

test("redirectLine writes named-parameter patterns the API accepts", () => {
  expect(redirectLine(redirect("/news/:slug/", "/blog/:slug/"))).toBe("/news/:slug/ /blog/:slug/ 301");
  expect(redirectLine(redirect("/:lang/docs/*", "https://docs.example.test/:lang/:splat", 302))).toBe(
    "/:lang/docs/* https://docs.example.test/:lang/:splat 302",
  );
});

test("redirectLine drops sources the API refuses: nested wildcards, bad or repeated names, force flags", () => {
  for (const source of ["/old/*/x", "/blog/:1st", "/blog/:", "/:a/:a", "/blog/:splat", "/old!"]) {
    expect(redirectLine(redirect(source, "/"))).toBeNull();
  }
});

test("redirectLine drops named-parameter targets that could not expand the same way", () => {
  const cases: [string, string][] = [
    ["/news/:slug/", "/blog/?q=:slug"],
    ["/news/:slug/", "https://:slug.example.test/"],
    ["/news/:slug/", "/blog/:other/"],
    ["/news/:slug/", "/blog/:splat"],
  ];
  for (const [source, target] of cases) {
    expect(redirectLine(redirect(source, target))).toBeNull();
  }
});

test("byPrecedence orders rules the way the front door picks them", () => {
  const sources = ["/blog/*", "/:lang/x/", "/blog/:slug/", "/blog/exact/", "/a/"];
  const ordered = sources.map((s) => redirect(s, "/elsewhere/")).sort(byPrecedence).map((r) => r.source_path);
  expect(ordered).toEqual(["/a/", "/blog/exact/", "/blog/:slug/", "/blog/*", "/:lang/x/"]);
});

test("redirectLine drops sources and targets that are not site paths", () => {
  const cases: [string, string][] = [
    ["//evil.example/x", "/"],
    ["/\\evil.example", "/"],
    ["old", "/"],
    ["/old/", "//evil.example/"],
    ["/old/", "/\\evil.example"],
    ["/old/", "javascript:alert(1)"],
    ["/old\u0000/", "/"],
    ["/old/", "/new\u0085/"],
  ];
  for (const [source, target] of cases) {
    expect(redirectLine(redirect(source, target))).toBeNull();
  }
});

test("redirectLine drops splat targets that cannot expand safely", () => {
  const cases: [string, string][] = [
    ["/old/", "/new/:splat"],
    ["/old/*", "/new/?x=:splat"],
    ["/old/*", "https://:splat.example.test/"],
  ];
  for (const [source, target] of cases) {
    expect(redirectLine(redirect(source, target))).toBeNull();
  }
});

test("commentLine keeps unavailable redirects inside one comment line", () => {
  expect(commentLine(redirect("/gone/", "/", 410))).toBe("# 410 /gone/ -> /");
  expect(commentLine(redirect("/gone/\n/* /evil 200", "/", 451))).toBeNull();
});

test("firstPageLines redirects every list's page/1/ to the list itself", () => {
  const langs: Language[] = [
    { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
    { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
  ];
  const terms = [
    { taxonomy: "category", slug: "news", lang: "en" },
    { taxonomy: "tag", slug: "alt", lang: "fr" },
  ] as Term[];
  expect(firstPageLines(langs, terms)).toEqual([
    "/blog/page/1/ /blog/ 301",
    "/de/blog/page/1/ /de/blog/ 301",
    "/category/news/page/1/ /category/news/ 301",
  ]);
});
