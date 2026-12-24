import { expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import type { Language, Redirect, SiteSettings, Term } from "../lib/cms";
import { modelWithEvent } from "../../test/content-model";
import { fallbackHeader, pruneBuildFallbacks, pruneFallbacks } from "../lib/redirect-fallbacks";
import { byPrecedence, commentLine, firstPageLines, redirectLine, redirectsFile } from "./_redirects";

const redirect = (source_path: string, target: string, status: Redirect["status"] = 301): Redirect => ({
  id: "id",
  source_path,
  target,
  status,
  only_when_missing: false,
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

test("an entry chosen as homepage redirects its own address to the language root", () => {
  const langs: Language[] = [
    { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
    { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
    { code: "fr", url_prefix: "fr", is_default: false, direction: "ltr" },
  ];
  const home = (type: string, slug: string) => ({ site_name: "", tagline: "", description: "", home: { type, slug } });
  const settings: SiteSettings = { languages: { en: home("event", "welcome"), de: home("page", "start"), fr: home("page", "home") } };
  const lines = redirectsFile([], langs, [], modelWithEvent(), settings).split("\n");
  expect(lines.filter((line) => /\/ (\/|\/de\/|\/fr\/) 301$/.test(line))).toEqual(["/events/welcome/ / 301", "/de/start/ /de/ 301"]);
});

const imported = (source_path: string): Redirect => ({ ...redirect(source_path, "/new/"), only_when_missing: true });
const english: Language[] = [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }];

// Builds a finished static export with files, writes the _redirects artifact
// for list into it and prunes it the way astro:build:done does.
const builtRedirects = async (list: Redirect[], files: string[], terms: Term[] = []) => {
  const dir = mkdtempSync(join(tmpdir(), "redirects-"));
  try {
    for (const file of files) {
      mkdirSync(dirname(join(dir, file)), { recursive: true });
      writeFileSync(join(dir, file), "x");
    }
    writeFileSync(join(dir, "_redirects"), redirectsFile(list, english, terms));
    pruneBuildFallbacks(dir);
    return await Bun.file(join(dir, "_redirects")).text();
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
};

test("an import fallback is written only where the finished build has nothing at its source", async () => {
  const list = [imported("/old/live/"), imported("/old/missing/"), imported("/old/file.txt"), imported("/old/page"), redirect("/editor/", "/x/")];
  const body = await builtRedirects(list, ["old/live/index.html", "old/file.txt", "old/page/index.html"]);
  const rules = body.split("\n").filter((line) => line && !line.startsWith("#"));
  expect(rules).toContain("/old/missing/ /new/ 301");
  expect(rules).toContain("/editor/ /x/ 301");
  for (const live of ["/old/live/", "/old/file.txt", "/old/page"]) {
    expect(rules.some((line) => line.startsWith(`${live} `))).toBe(false);
  }
});

test("an import fallback never goes ahead of a generated or editor rule for its source", async () => {
  const terms: Term[] = [{ id: "t", taxonomy: "category", slug: "news", lang: "en", name: "News", description: "", translation_group: "g" }];
  const list = [
    imported("/category/news/page/1/"),
    imported("/old/story/"),
    imported("/kept/"),
    redirect("/old/*", "/editor/"),
    redirect("/gone/:slug/", "/", 451),
    imported("/gone/thing/"),
  ];
  const body = await builtRedirects(list, [], terms);
  const rules = body.split("\n").filter((line) => line && !line.startsWith("#"));
  expect(rules.filter((line) => line.startsWith("/category/news/page/1/ "))).toEqual(["/category/news/page/1/ /category/news/ 301"]);
  expect(rules.some((line) => line.startsWith("/old/story/ "))).toBe(false);
  expect(rules.some((line) => line.startsWith("/gone/thing/ "))).toBe(false);
  expect(rules[rules.length - 1]).toBe("/kept/ /new/ 301");
  expect(rules.indexOf("/kept/ /new/ 301")).toBeGreaterThan(rules.indexOf("/category/news/page/1/ /category/news/ 301"));
});

test("an import fallback whose source can't be checked against the build is dropped", () => {
  const dir = mkdtempSync(join(tmpdir(), "redirects-"));
  try {
    const body = [fallbackHeader, "/%E0%A4%A/ /a/ 301", "/../about/ /b/ 301", "/nul%00/ /c/ 301", "/old/ /d/ 301"].join("\n");
    expect(pruneFallbacks(body, dir)).toBe([fallbackHeader, "/old/ /d/ 301"].join("\n"));
  } finally {
    rmSync(dir, { recursive: true });
  }
});
