import { expect, test } from "bun:test";
import type { Entry, Language, Term } from "./cms";
import { termPath } from "./paths";
import { PAGE_SIZE } from "./pagination";
import { modelWithTopic } from "../../test/content-model";
import { archiveAlternates, archiveRobots, entryTermGroups, renderTermTemplate, resolveTermSeo, taxonomyEyebrow, termNoindex, termVersions } from "./terms";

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

const post: Entry = { id: "e1", type: "post", slug: "hello", lang: "en", translation_group: "eg", title: "Hello", body: [], seo: {}, updated_at: "2026-01-01T00:00:00Z" };

test("a noindex archive offers no alternates", () => {
  const translations = [{ id: "t2", lang: "de", slug: "neuigkeiten", count: 3 }];
  const indexed = { term: { ...news, count: 3 }, entries: [post], translations };
  expect(archiveAlternates(indexed, langs, 1)).not.toEqual([]);
  const hidden = { ...indexed, term: { ...indexed.term, seo: { robots: "noindex" } } };
  expect(archiveAlternates(hidden, langs, 1)).toEqual([]);
  expect(archiveAlternates(indexed, langs, 1, { category: { noindex: true } })).toEqual([]);
});

test("an indexed archive does not offer a noindex translation as an alternate", () => {
  const fr: Language = { code: "fr", url_prefix: "fr", is_default: false, direction: "ltr" };
  const archive = {
    term: { ...news, count: 3 },
    entries: [post],
    translations: [
      { id: "t2", lang: "de", slug: "neuigkeiten", count: 3, robots: "NoIndex, follow" },
      { id: "t3", lang: "fr", slug: "nouvelles", count: 3, robots: "" },
    ],
  };
  const hreflangs = archiveAlternates(archive, [...langs, fr], 1).map((alternate) => alternate.hreflang);
  expect(hreflangs).toContain("fr");
  expect(hreflangs).not.toContain("de");
  const onlyNoindex = { ...archive, translations: [{ id: "t2", lang: "de", slug: "neuigkeiten", count: 3, robots: "noindex" }] };
  expect(archiveAlternates(onlyNoindex, langs, 1)).toEqual([]);
});

test("an archive that overrides its taxonomy's noindex default offers only translations that also override it", () => {
  const fr: Language = { code: "fr", url_prefix: "fr", is_default: false, direction: "ltr" };
  const archive = {
    term: { ...news, count: 3, seo: { robots: "index, follow" } },
    entries: [post],
    translations: [
      { id: "t2", lang: "de", slug: "neuigkeiten", count: 3, robots: "" },
      { id: "t3", lang: "fr", slug: "nouvelles", count: 3, robots: "index" },
    ],
  };
  const hreflangs = archiveAlternates(archive, [...langs, fr], 1, { category: { noindex: true } }).map((alternate) => alternate.hreflang);
  expect(hreflangs).toContain("fr");
  expect(hreflangs).not.toContain("de");
});

test("archiveRobots uses the term's robots value and adds noindex to an empty archive's directives", () => {
  expect(archiveRobots({ taxonomy: "tag" }, undefined, false)).toBe("");
  expect(archiveRobots({ taxonomy: "tag" }, undefined, true)).toBe("noindex");
  expect(archiveRobots({ taxonomy: "tag", seo: { robots: " noindex, nofollow " } }, undefined, false)).toBe("noindex, nofollow");
  expect(archiveRobots({ taxonomy: "tag", seo: { robots: "nofollow" } }, undefined, false)).toBe("nofollow");
  expect(archiveRobots({ taxonomy: "tag", seo: { robots: "nofollow, noarchive" } }, undefined, true)).toBe("noindex, nofollow, noarchive");
  expect(archiveRobots({ taxonomy: "tag", seo: { robots: "noindex, nofollow" } }, undefined, true)).toBe("noindex, nofollow");
});

test("a non-string robots value saved before validation counts as absent", () => {
  const legacy: Term = JSON.parse('{"id":"t9","taxonomy":"tag","lang":"en","slug":"go","name":"Go","description":"","translation_group":"g","seo":{"robots":true}}');
  expect(archiveRobots(legacy, undefined, false)).toBe("");
  expect(archiveRobots(legacy, undefined, true)).toBe("noindex");
  expect(archiveRobots(legacy, { tag: { noindex: true } }, false)).toBe("noindex");
  expect(termNoindex(legacy, undefined)).toBe(false);
});

test("archiveRobots falls back to the taxonomy's noindex default only without a robots value of its own", () => {
  const templates = { tag: { noindex: true } };
  expect(archiveRobots({ taxonomy: "tag" }, templates, false)).toBe("noindex");
  expect(archiveRobots({ taxonomy: "category" }, templates, false)).toBe("");
  expect(archiveRobots({ taxonomy: "tag", seo: { robots: "index, follow" } }, templates, false)).toBe("index, follow");
  expect(archiveRobots({ taxonomy: "tag", seo: { robots: "follow" } }, templates, true)).toBe("noindex, follow");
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
  expect(resolveTermSeo({ ...term, description: "" }, {}, "My Site", "Site default")).toEqual({ title: "News", description: "Site default" });
});

test("termNoindex follows the taxonomy's SEO default", () => {
  const templates = { tag: { noindex: true } };
  expect(termNoindex({ taxonomy: "tag" }, templates)).toBe(true);
  expect(termNoindex({ taxonomy: "category" }, templates)).toBe(false);
  expect(termNoindex({ taxonomy: "tag" }, undefined)).toBe(false);
  expect(termNoindex({ taxonomy: "tag", seo: { robots: "index" } }, templates)).toBe(false);
  expect(termNoindex({ taxonomy: "category", seo: { robots: "NOINDEX" } }, templates)).toBe(true);
});

test("a declared taxonomy takes the site-wide templates only", () => {
  const templates = {
    title: "%title% · %site%",
    tag: { title: "Tag %title%", description: "Tag description", noindex: true },
    // A taxonomy may have the key of a content type, whose defaults are not its own.
    event: { title: "Event %title%", noindex: true },
  };
  for (const taxonomy of ["topic", "event", "title"]) {
    const term = { ...news, taxonomy, description: "Term description" };
    expect(resolveTermSeo(term, templates, "My Site")).toEqual({ title: "News · My Site", description: "Term description" });
    expect(archiveRobots(term, templates, false)).toBe("");
  }
  expect(archiveRobots({ taxonomy: "topic", seo: { robots: "noindex" } }, templates, false)).toBe("noindex");
});

test("a translated topic's archives link each other", () => {
  const archive = { term: { ...news, taxonomy: "topic", slug: "climate", count: 1 }, entries: [post], translations: [{ id: "t2", lang: "de", slug: "klima", count: 1 }] };
  expect(archiveAlternates(archive, langs, 1, undefined, modelWithTopic())).toEqual([
    { hreflang: "en", href: "/topics/climate/" },
    { hreflang: "de", href: "/de/topics/klima/" },
    { hreflang: "x-default", href: "/topics/climate/" },
  ]);
});

test("taxonomyEyebrow capitalises the singular", () => {
  expect(["category", "tag", "topic"].map((taxonomy) => taxonomyEyebrow(taxonomy, modelWithTopic()))).toEqual(["Category", "Tag", "Topic"]);
});

test("entryTermGroups lists declared taxonomies by label, linked where there is an archive", () => {
  const term = (taxonomy: string, slug: string, name: string) => ({ id: slug, taxonomy, slug, name });
  const terms = [term("category", "news", "News"), term("series", "part-one", "Part one"), term("tag", "go", "Go"), term("topic", "klima", "Klima"), term("topic", "meer", "Meer")];
  expect(entryTermGroups({ lang: "de", terms }, langs, modelWithTopic())).toEqual([
    { key: "topic", label: "Topics", terms: [{ name: "Klima", href: "/de/topics/klima/" }, { name: "Meer", href: "/de/topics/meer/" }] },
    { key: "series", label: "Series", terms: [{ name: "Part one", href: "" }] },
  ]);
  expect(entryTermGroups({ lang: "de", terms: terms.slice(0, 1) }, langs, modelWithTopic())).toEqual([]);
  expect(entryTermGroups({ lang: "de", terms }, langs, { model_hash: "", types: [] })).toEqual([]);
});
