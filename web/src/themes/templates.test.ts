import { readdirSync } from "node:fs";
import { expect, test } from "bun:test";
import { resolveTemplate, templateCandidates } from "./templates";

test("orders single templates by slug, type, then generic fallbacks", () => {
  expect(templateCandidates({ kind: "single", type: "post", slug: "hello-world" })).toEqual([
    "single-post-hello-world",
    "single-post",
    "single",
    "singular",
    "index",
  ]);
});

test("orders page templates by slug, type, then generic fallbacks", () => {
  expect(templateCandidates({ kind: "page", slug: "about-us" })).toEqual([
    "page-about-us",
    "page",
    "singular",
    "index",
  ]);
});

test("orders archive templates by type then generic fallbacks", () => {
  expect(templateCandidates({ kind: "archive", type: "post" })).toEqual([
    "archive-post",
    "archive",
    "index",
  ]);
});

test("orders taxonomy templates by term, taxonomy, then generic fallbacks", () => {
  expect(templateCandidates({ kind: "taxonomy", taxonomy: "category", slug: "news" })).toEqual([
    "category-news",
    "category",
    "archive",
    "index",
  ]);
  expect(templateCandidates({ kind: "taxonomy", taxonomy: "tag", slug: "go" })).toEqual([
    "tag-go",
    "tag",
    "archive",
    "index",
  ]);
});

test("orders search and 404 templates before the index fallback", () => {
  expect(templateCandidates({ kind: "search" })).toEqual(["search", "index"]);
  expect(templateCandidates({ kind: "not-found" })).toEqual(["404", "index"]);
});

test("resolves the first candidate present in the theme", () => {
  const available = new Set(["single-post", "single", "index"]);
  expect(resolveTemplate(available, { kind: "single", type: "post", slug: "hello-world" })).toBe("single-post");
});

test("resolves a slug-specific template before a type template", () => {
  const available = new Set(["page-about-us", "page", "index"]);
  expect(resolveTemplate(available, { kind: "page", slug: "about-us" })).toBe("page-about-us");
});

test("falls back to the index template", () => {
  expect(resolveTemplate(new Set(["index"]), { kind: "search" })).toBe("index");
  expect(resolveTemplate(new Set<string>(), { kind: "not-found" })).toBeUndefined();
});

function themeTemplateFiles(theme: string): Set<string> {
  return new Set(
    readdirSync(new URL(`./${theme}/`, import.meta.url))
      .filter((file) => file.endsWith(".astro"))
      .map((file) => file.slice(0, -".astro".length)),
  );
}

test("both shipped themes resolve the generic templates they provide", () => {
  for (const theme of ["starter", "business"]) {
    const available = themeTemplateFiles(theme);
    expect(resolveTemplate(available, { kind: "single", type: "post", slug: "hello-world" })).toBe("singular");
    expect(resolveTemplate(available, { kind: "page", slug: "about-us" })).toBe("singular");
    expect(resolveTemplate(available, { kind: "archive", type: "post" })).toBe("archive");
    expect(resolveTemplate(available, { kind: "taxonomy", taxonomy: "category", slug: "news" })).toBe("archive");
    expect(resolveTemplate(available, { kind: "search" })).toBe("search");
    expect(resolveTemplate(available, { kind: "not-found" })).toBe("404");
  }
});

test("a declared custom type gets its own single and archive template candidates", () => {
  expect(templateCandidates({ kind: "single", type: "event", slug: "launch" })).toEqual(["single-event-launch", "single-event", "single", "singular", "index"]);
  expect(templateCandidates({ kind: "archive", type: "event" })).toEqual(["archive-event", "archive", "index"]);
});

test("a declared taxonomy's templates start with taxonomy-", () => {
  expect(templateCandidates({ kind: "taxonomy", taxonomy: "topic", slug: "climate" })).toEqual(["taxonomy-topic-climate", "taxonomy-topic", "archive", "index"]);
  const available = new Set(["taxonomy-topic", "archive", "search"]);
  expect(resolveTemplate(available, { kind: "taxonomy", taxonomy: "topic", slug: "climate" })).toBe("taxonomy-topic");
  expect(resolveTemplate(available, { kind: "taxonomy", taxonomy: "category", slug: "climate" })).toBe("archive");
  expect(resolveTemplate(available, { kind: "taxonomy", taxonomy: "search", slug: "climate" })).toBe("archive");
});
