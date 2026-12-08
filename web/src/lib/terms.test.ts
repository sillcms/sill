import { expect, test } from "bun:test";
import type { Language } from "./cms";
import { termPath } from "./paths";
import { PAGE_SIZE } from "./pagination";
import { archiveAlternates, termVersions } from "./terms";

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
