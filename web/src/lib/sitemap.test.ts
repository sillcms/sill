import { expect, test } from "bun:test";
import type { Entry, Language } from "./cms";
import { languageSitemapXml, sitemapIndexXml, urlSetXml } from "./sitemap";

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

test("sitemapIndexXml escapes sitemap locations", () => {
  const xml = sitemapIndexXml([{ loc: "https://example.test/sitemap.xml?a=1&b=2" }]);
  expect(xml).toContain("https://example.test/sitemap.xml?a=1&amp;b=2");
});
