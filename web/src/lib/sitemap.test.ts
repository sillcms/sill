import { expect, test } from "bun:test";
import { modelWithEvent, modelWithTopic, pagelessTypeModel } from "../../test/content-model";
import type { Entry, Language, Term } from "./cms";
import { blogIndexAlternates, languageSitemapCacheTags, languageSitemapXml, sitemapIndexXml, urlSetXml } from "./sitemap";

const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
];

const makeEntry = (overrides: Partial<Entry>): Entry => ({
  id: "00000000-0000-0000-0000-000000000001",
  type: "post",
  slug: "hello",
  lang: "en",
  translation_group: "group-1",
  title: "Hello",
  body: [],
  seo: {},
  published_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-02T03:04:05Z",
  ...overrides,
});

test("urlSetXml escapes ampersands and angle brackets in URLs", () => {
  const xml = urlSetXml([{
    loc: "https://example.test/search?a=1&b=<tag>",
    alternates: [{ hreflang: "en", href: "https://example.test/en?x=<&>" }],
  }]);
  expect(xml).toContain("https://example.test/search?a=1&amp;b=&lt;tag&gt;");
  expect(xml).toContain("https://example.test/en?x=&lt;&amp;&gt;");
  expect(xml).not.toContain("b=<tag>");
});

test("languageSitemapXml includes lastmod, translation hreflang links, and x-default", () => {
  const en = makeEntry({});
  const de = makeEntry({
    id: "00000000-0000-0000-0000-000000000002",
    slug: "hallo",
    lang: "de",
    updated_at: "2026-01-03T00:00:00Z",
  });
  const xml = languageSitemapXml([en, de], langs, "https://example.test", "en");
  expect(xml).toContain("<loc>https://example.test/blog/hello/</loc>");
  expect(xml).toContain("<lastmod>2026-01-02T03:04:05Z</lastmod>");
  expect(xml).toContain('hreflang="en" href="https://example.test/blog/hello/"');
  expect(xml).toContain('hreflang="de" href="https://example.test/de/blog/hallo/"');
  expect(xml).toContain('hreflang="x-default" href="https://example.test/blog/hello/"');
  expect(xml).toContain("<loc>https://example.test/blog/</loc>");
  expect(xml).toContain("<loc>https://example.test/blog/</loc>\n    <lastmod>2026-01-02T03:04:05Z</lastmod>");
  expect(xml).toContain('hreflang="de" href="https://example.test/de/blog/"');
});

test("languageSitemapXml lists a configured home and its hreflang only at the language root", () => {
  const en = makeEntry({ type: "page", slug: "welcome" });
  const de = makeEntry({ id: "00000000-0000-0000-0000-000000000002", type: "page", slug: "start", lang: "de" });
  const settings = {
    languages: {
      en: { home: { type: "page" as const, slug: "welcome" } },
      de: { home: { type: "page" as const, slug: "start" } },
    },
  };
  const xml = languageSitemapXml([en, de], langs, "https://example.test", "de", { settings });
  expect(xml).toContain("<loc>https://example.test/de/</loc>");
  expect(xml).toContain('hreflang="en" href="https://example.test/"');
  expect(xml).toContain('hreflang="x-default" href="https://example.test/"');
  expect(xml).not.toContain("start/");
  expect(xml).not.toContain("welcome/");
});

test("languageSitemapXml skips entries whose robots rule contains noindex", () => {
  const indexed = makeEntry({});
  const hidden = makeEntry({
    id: "00000000-0000-0000-0000-000000000003",
    slug: "hidden",
    translation_group: "group-2",
    seo: { robots: "noindex, nofollow" },
  });
  const xml = languageSitemapXml([indexed, hidden], langs, "https://example.test", "en");
  expect(xml).toContain("https://example.test/blog/hello/");
  expect(xml).not.toContain("https://example.test/blog/hidden/");
});

test("languageSitemapXml does not reference noindex translations as alternates", () => {
  const en = makeEntry({});
  const hiddenDe = makeEntry({
    id: "00000000-0000-0000-0000-000000000004",
    slug: "versteckt",
    lang: "de",
    seo: { robots: "noindex" },
  });
  const xml = languageSitemapXml([en, hiddenDe], langs, "https://example.test", "en");
  expect(xml).not.toContain("versteckt");
  expect(xml).toContain('hreflang="x-default" href="https://example.test/blog/hello/"');
});

test("languageSitemapXml includes a declared type's entries and list at its URL pattern", () => {
  const model = modelWithEvent();
  const event = makeEntry({ type: "event", slug: "launch", updated_at: "2026-02-01T00:00:00Z" });
  const xml = languageSitemapXml([event], langs, "https://example.test", "en", { model });
  expect(xml).toContain("<loc>https://example.test/events/</loc>");
  expect(xml).toContain("<loc>https://example.test/events/launch/</loc>");
  expect(xml).toContain("<lastmod>2026-02-01T00:00:00Z</lastmod>");
  expect(languageSitemapCacheTags([event], langs.slice(0, 1), "en", [], model)).toContain("list:event:en");
});

test("sitemapIndexXml escapes sitemap locations", () => {
  const xml = sitemapIndexXml([{ loc: "https://example.test/sitemap.xml?a=1&b=2" }]);
  expect(xml).toContain("https://example.test/sitemap.xml?a=1&amp;b=2");
});

const makeTerm = (overrides: Partial<Term>): Term => ({
  id: "term-1",
  taxonomy: "category",
  lang: "en",
  slug: "news",
  name: "News",
  description: "",
  translation_group: "term-group-1",
  count: 1,
  ...overrides,
});

test("languageSitemapXml lists term archives with entries and their translations", () => {
  const en = makeTerm({});
  const de = makeTerm({ id: "term-2", lang: "de", slug: "neuigkeiten" });
  const empty = makeTerm({ id: "term-3", slug: "empty", translation_group: "term-group-2", count: 0 });
  const xml = languageSitemapXml([], langs, "https://example.test", "en", { terms: [en, de, empty] });
  expect(xml).toContain("<loc>https://example.test/category/news/</loc>");
  expect(xml).toContain('hreflang="de" href="https://example.test/de/category/neuigkeiten/"');
  expect(xml).toContain('hreflang="x-default" href="https://example.test/category/news/"');
  expect(xml).not.toContain("<loc>https://example.test/de/category/neuigkeiten/</loc>");
  expect(xml).not.toContain("/category/empty/");
});

test("languageSitemapXml leaves out noindex term archives and their hreflang references", () => {
  const en = makeTerm({});
  const de = makeTerm({ id: "term-2", lang: "de", slug: "neuigkeiten", seo: { robots: "NoIndex, follow" } });
  const enXml = languageSitemapXml([], langs, "https://example.test", "en", { terms: [en, de] });
  expect(enXml).toContain("<loc>https://example.test/category/news/</loc>");
  expect(enXml).not.toContain("neuigkeiten");
  const deXml = languageSitemapXml([], langs, "https://example.test", "de", { terms: [en, de] });
  expect(deXml).not.toContain("neuigkeiten");
});

test("a term's own robots value overrides its taxonomy's noindex default in the sitemap", () => {
  const tag = makeTerm({ id: "term-4", taxonomy: "tag", slug: "go", translation_group: "term-group-3", seo: { robots: "index, follow" } });
  const settings = { languages: {}, seo_templates: { tag: { noindex: true } } };
  const xml = languageSitemapXml([], langs, "https://example.test", "en", { terms: [tag], settings });
  expect(xml).toContain("<loc>https://example.test/tag/go/</loc>");
});

test("languageSitemapXml leaves out types and taxonomies whose SEO default is noindex", () => {
  const post = makeEntry({});
  const indexedPost = makeEntry({ id: "00000000-0000-0000-0000-000000000005", slug: "kept", translation_group: "group-3", seo: { robots: "index, follow" } });
  const page = makeEntry({ id: "00000000-0000-0000-0000-000000000006", type: "page", slug: "about", translation_group: "group-4" });
  const category = makeTerm({});
  const tag = makeTerm({ id: "term-4", taxonomy: "tag", slug: "go", translation_group: "term-group-3" });
  const settings = { languages: {}, seo_templates: { post: { noindex: true }, tag: { noindex: true } } };
  const xml = languageSitemapXml([post, indexedPost, page], langs, "https://example.test", "en", { terms: [category, tag], settings });
  expect(xml).not.toContain("/blog/hello/");
  expect(xml).toContain("<loc>https://example.test/blog/kept/</loc>");
  expect(xml).toContain("<loc>https://example.test/about/</loc>");
  expect(xml).toContain("<loc>https://example.test/category/news/</loc>");
  expect(xml).not.toContain("/tag/go/");
});

test("blogIndexAlternates lists every language's blog index and x-default, as the sitemap does", () => {
  const alternates = blogIndexAlternates(langs, "https://example.test");
  expect(alternates).toEqual([
    { hreflang: "en", href: "https://example.test/blog/" },
    { hreflang: "de", href: "https://example.test/de/blog/" },
    { hreflang: "x-default", href: "https://example.test/blog/" },
  ]);
  const xml = languageSitemapXml([], langs, "https://example.test", "de");
  for (const alternate of alternates) {
    expect(xml).toContain(`hreflang="${alternate.hreflang}" href="${alternate.href}"`);
  }
});

// Purge tags written by content.TagsForChange in api/internal/content/content.go.
const publishTags = (entry: Entry) => [`entry:${entry.id}`, `group:${entry.translation_group}`, `list:${entry.type}:${entry.lang}`, `lang:${entry.lang}`];
const editTags = (entry: Entry) => [`entry:${entry.id}`, `group:${entry.translation_group}`, `list:${entry.type}:${entry.lang}`];
const purges = (cached: string[], purged: string[]) => purged.some((tag) => cached.includes(tag));

test("publishing an entry purges its language sitemap and the other languages' sitemaps", () => {
  const en = makeEntry({});
  const de = makeEntry({ id: "00000000-0000-0000-0000-000000000005", lang: "de", slug: "hallo" });
  expect(purges(languageSitemapCacheTags([en], langs, "de"), publishTags(de))).toBe(true);
  expect(purges(languageSitemapCacheTags([en], langs, "en"), publishTags(de))).toBe(true);
});

test("editing a page's body purges its language sitemap, whose lastmod changes", () => {
  const page = makeEntry({ type: "page", slug: "about" });
  expect(purges(languageSitemapCacheTags([page], langs, "en"), editTags(page))).toBe(true);
});

test("marking a translation noindex purges the other languages' sitemaps, which list it as an alternate", () => {
  const en = makeEntry({});
  const de = makeEntry({ id: "00000000-0000-0000-0000-000000000005", lang: "de", slug: "hallo", type: "page" });
  expect(purges(languageSitemapCacheTags([en, de], langs, "en"), editTags(de))).toBe(true);
});

test("publishing the first post of a language purges that language's sitemap blog lastmod", () => {
  const post = makeEntry({ lang: "de" });
  expect(purges(languageSitemapCacheTags([], langs, "de"), editTags(post))).toBe(true);
});

test("renaming a term or giving it its first post purges every sitemap that lists it or its translation", () => {
  const en = makeTerm({});
  const de = makeTerm({ id: "term-2", lang: "de", slug: "neuigkeiten" });
  // Term writes send term:<id> (api/internal/terms/terms.go); a slug change sends nothing else.
  expect(purges(languageSitemapCacheTags([], langs, "en", [en, de]), [`term:${en.id}`])).toBe(true);
  expect(purges(languageSitemapCacheTags([], langs, "en", [en, de]), [`term:${de.id}`])).toBe(true);
});

test("languageSitemapXml leaves out entries of a type without pages of its own", () => {
  const event = makeEntry({ type: "event", slug: "meetup" });
  const xml = languageSitemapXml([event], langs, "https://example.test", "en", { model: pagelessTypeModel() });
  expect(xml).not.toContain("meetup");
  expect(xml).not.toContain("<loc>https://example.test/</loc>");
});

test("languageSitemapXml lists a declared taxonomy's archives under the rules for categories", () => {
  const en = makeTerm({ id: "climate-en", taxonomy: "topic", slug: "climate" });
  const de = makeTerm({ id: "climate-de", taxonomy: "topic", slug: "klima", lang: "de" });
  const other = { taxonomy: "topic", translation_group: "term-group-2" };
  const terms = [
    en,
    de,
    makeTerm({ ...other, id: "empty", slug: "empty", count: 0 }),
    makeTerm({ ...other, id: "hidden", slug: "hidden", seo: { robots: "noindex" } }),
    makeTerm({ ...other, id: "part-one", taxonomy: "series", slug: "part-one" }),
  ];
  // "topic" is not a key of the settings' templates; a value stored under it is not a term default.
  const settings = { languages: {}, seo_templates: { tag: { noindex: true }, topic: { noindex: true } } };
  const model = modelWithTopic();
  const xml = languageSitemapXml([], langs, "https://example.test", "en", { terms, settings, model });
  expect([...xml.matchAll(/<loc>(.*)<\/loc>/g)].map((match) => match[1])).toEqual([
    "https://example.test/blog/",
    "https://example.test/events/",
    "https://example.test/topics/climate/",
  ]);
  expect(xml).toContain('hreflang="de" href="https://example.test/de/topics/klima/"');
  expect(xml).toContain('hreflang="x-default" href="https://example.test/topics/climate/"');
  const tags = languageSitemapCacheTags([], langs, "en", terms, model);
  expect(tags).toContain("term:climate-de");
  expect(tags).not.toContain("term:part-one");
});

test("sitemap URLs use the canonical encoded spelling of a Unicode slug", () => {
  const entry = makeEntry({ slug: "معلومات-الزوار" });
  const xml = languageSitemapXml([entry], langs, "https://example.test", "en");
  expect(xml).toContain("<loc>https://example.test/blog/%D9%85%D8%B9%D9%84%D9%88%D9%85%D8%A7%D8%AA-%D8%A7%D9%84%D8%B2%D9%88%D8%A7%D8%B1/</loc>");
  expect(xml).not.toContain("معلومات");
});
