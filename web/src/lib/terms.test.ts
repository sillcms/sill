import { expect, test } from "bun:test";
import type { Language } from "./cms";
import { termPath } from "./paths";
import { PAGE_SIZE } from "./pagination";
import { archiveAlternates, archiveRobots, renderTermTemplate, resolveTermSeo, termVersions } from "./terms";

const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
];

test("termPath puts the taxonomy after the language prefix", () => {
  expect(termPath({ taxonomy: "category", slug: "news", lang: "en" }, langs)).toBe("/category/news/");
  expect(termPath({ taxonomy: "tag", slug: "neu", lang: "de" }, langs)).toBe("/de/tag/neu/");
});

test("termVersions lists translations in language order and drops unknown languages", () => {
  const versions = termVersions(
    { taxonomy: "tag", lang: "de", slug: "neu" },
    [{ lang: "fr", slug: "nouveau", count: 1 }, { lang: "en", slug: "new", count: 1 }],
    langs,
  );
  expect(versions).toEqual([
    { lang: "en", href: "/tag/new/", current: false },
    { lang: "de", href: "/de/tag/neu/", current: true },
  ]);
});

test("termVersions leaves out translations with no published entries but keeps the current archive", () => {
  const versions = termVersions(
    { taxonomy: "category", lang: "en", slug: "news" },
    [{ lang: "de", slug: "neuigkeiten", count: 0 }],
    langs,
  );
  expect(versions).toEqual([{ lang: "en", href: "/category/news/", current: true }]);
});

const news = { taxonomy: "category" as const, lang: "en", slug: "news", name: "News", description: "", id: "t1", translation_group: "g" };

test("an empty archive offers no alternates even when a translation has entries", () => {
  const archive = { term: { ...news, count: 0 }, entries: [], translations: [{ id: "t2", lang: "de", slug: "neuigkeiten", count: 3 }] };
  expect(archiveAlternates(archive, langs, 1)).toEqual([]);
});

test("a noindex archive offers no alternates", () => {
  const entry = { id: "e1" } as never;
  const translations = [{ id: "t2", lang: "de", slug: "neuigkeiten", count: 3 }];
  const indexed = { term: { ...news, count: 3 }, entries: [entry], translations };
  expect(archiveAlternates(indexed, langs, 1)).not.toEqual([]);
  const hidden = { ...indexed, term: { ...indexed.term, seo: { robots: "noindex" } } };
  expect(archiveAlternates(hidden, langs, 1)).toEqual([]);
});

test("archiveRobots uses the term's robots value and marks an empty archive noindex", () => {
  expect(archiveRobots({}, false)).toBe("");
  expect(archiveRobots({ seo: { robots: " noindex, nofollow " } }, false)).toBe("noindex, nofollow");
  expect(archiveRobots({ seo: { robots: "nofollow" } }, false)).toBe("nofollow");
  expect(archiveRobots({ seo: { robots: "nofollow" } }, true)).toBe("noindex");
  expect(archiveRobots({ seo: { robots: "noindex, nofollow" } }, true)).toBe("noindex, nofollow");
});

test("a later archive page keeps its page number only where the translation has that page", () => {
  const threeLangs: Language[] = [...langs, { code: "fr", url_prefix: "fr", is_default: false, direction: "ltr" }];
  const entry = { id: "e1" } as never;
  const translations = [
    { id: "t2", lang: "de", slug: "neuigkeiten", count: PAGE_SIZE },
    { id: "t3", lang: "fr", slug: "nouvelles", count: 0 },
  ];
  const archive = { term: { ...news, count: PAGE_SIZE + 1 }, entries: [entry], translations };
  expect(archiveAlternates(archive, threeLangs, 2)).toEqual([
    { hreflang: "en", href: "/category/news/page/2/" },
    { hreflang: "de", href: "/de/category/neuigkeiten/" },
    { hreflang: "x-default", href: "/category/news/page/2/" },
  ]);
});


test("renderTermTemplate replaces the documented variables as plain text", () => {
  const term = { ...news, name: "News <breaking>", description: "Stories & analysis" };
  expect(renderTermTemplate("%title% · %site% — %description%", term, "Site <one>")).toBe(
    "News <breaking> · Site <one> — Stories & analysis",
  );
  expect(renderTermTemplate("100% useful %unknown%", term, "Site")).toBe("100% useful %unknown%");
});

test("renderTermTemplate inserts replacement values literally", () => {
  const term = { ...news, name: "Deals $& %site% Steals", description: "News about %title%" };
  expect(renderTermTemplate("%title% | %site% | %description%", term, "Shop $' %title% Co")).toBe(
    "Deals $& %site% Steals | Shop $' %title% Co | News about %title%",
  );
});

test("resolveTermSeo applies term, type and site-default precedence", () => {
  const templates = {
    title: "Default %title% · %site%",
    description: "Default description",
    category: { title: "Category %title% · %site%", description: "Category description" },
    tag: { title: "Tag %title% · %site%" },
  };
  const term = { ...news, description: "Term description" };
  expect(resolveTermSeo(term, templates, "My Site")).toEqual({
    title: "Category News · My Site",
    description: "Category description",
  });
  expect(resolveTermSeo({ ...term, taxonomy: "tag" as const }, templates, "My Site").title).toBe("Tag News · My Site");
  expect(resolveTermSeo({ ...term, seo: { title: "Term title", description: "Term SEO description" } }, templates, "My Site")).toEqual({
    title: "Term title",
    description: "Term SEO description",
  });
  expect(resolveTermSeo(term, {}, "My Site")).toEqual({ title: "News", description: "Term description" });
});
