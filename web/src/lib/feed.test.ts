import { expect, test } from "bun:test";
import { modelWithEvent, pagelessTypeModel } from "../../test/content-model";
import type { Entry, Language, SiteSettings } from "./cms";
import { feedCacheTags, feedPosts, feedTypes, rssXml } from "./feed";

const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
];

let next = 0;
const makeEntry = (overrides: Partial<Entry>): Entry => ({
  id: `00000000-0000-0000-0000-${String(++next).padStart(12, "0")}`,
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

const channel = { title: "Site", description: "About" };

test("rssXml escapes titles, descriptions and the channel", () => {
  const xml = rssXml(
    [makeEntry({ title: `Tom & "Jerry" <b>`, seo: { description: "a < b & c" } })],
    langs, "https://example.test", "en",
    { title: "A & B", description: "<desc>" },
  );
  expect(xml).toContain("<title>Tom &amp; &quot;Jerry&quot; &lt;b&gt;</title>");
  expect(xml).toContain("<description>a &lt; b &amp; c</description>");
  expect(xml).toContain("<title>A &amp; B</title>");
  expect(xml).toContain("<description>&lt;desc&gt;</description>");
  expect(xml).not.toContain("<b>");
});

test("rssXml uses absolute URLs for the channel, self link and items", () => {
  const xml = rssXml([makeEntry({ slug: "hallo", lang: "de" })], langs, "https://example.test/", "de", channel);
  expect(xml).toContain("<link>https://example.test/de/blog/</link>");
  expect(xml).toContain('<atom:link href="https://example.test/rss-de.xml" rel="self"');
  expect(xml).toContain("<link>https://example.test/de/blog/hallo/</link>");
  expect(xml).toContain('<guid isPermaLink="true">https://example.test/de/blog/hallo/</guid>');
  expect(xml).toContain("<language>de</language>");
});

test("rssXml sets lastBuildDate from the newest item update and pubDate in RFC 822", () => {
  const xml = rssXml([
    makeEntry({ published_at: "2026-03-01T10:00:00Z", updated_at: "2026-03-05T00:00:00Z" }),
    makeEntry({ published_at: "2026-02-01T10:00:00Z", updated_at: "2026-04-01T12:30:00Z" }),
  ], langs, "https://example.test", "en", channel);
  expect(xml).toContain("<lastBuildDate>Wed, 01 Apr 2026 12:30:00 GMT</lastBuildDate>");
  expect(xml).toContain("<pubDate>Sun, 01 Mar 2026 10:00:00 GMT</pubDate>");
});

test("rssXml omits lastBuildDate and items for a language without posts", () => {
  const xml = rssXml([], langs, "https://example.test", "en", channel);
  expect(xml).not.toContain("<lastBuildDate>");
  expect(xml).not.toContain("<item>");
  expect(xml).toContain("</channel>");
});

test("feedPosts orders newest first and keeps only this language's indexable posts", () => {
  const posts = feedPosts([
    makeEntry({ slug: "old", published_at: "2026-01-01T00:00:00Z" }),
    makeEntry({ slug: "new", published_at: "2026-03-01T00:00:00Z" }),
    makeEntry({ slug: "mid", published_at: "2026-02-01T00:00:00Z" }),
    makeEntry({ slug: "page", type: "page", published_at: "2026-04-01T00:00:00Z" }),
    makeEntry({ slug: "german", lang: "de", published_at: "2026-04-01T00:00:00Z" }),
    makeEntry({ slug: "hidden", seo: { robots: "noindex" }, published_at: "2026-04-01T00:00:00Z" }),
  ], "en");
  expect(posts.map((post) => post.slug)).toEqual(["new", "mid", "old"]);
});

test("the feed leaves out posts the site-wide default hides from search engines", () => {
  const settings: SiteSettings = { languages: {}, seo_templates: { post: { noindex: true } } };
  const shown = makeEntry({ slug: "shown", published_at: "2026-01-01T00:00:00Z", seo: { robots: "index" } });
  expect(feedPosts([makeEntry({ published_at: "2026-01-02T00:00:00Z" }), shown], "en", settings).map((post) => post.slug)).toEqual(["shown"]);
});

test("feedPosts clamps the feed to 20 items", () => {
  const many = Array.from({ length: 30 }, (_, i) =>
    makeEntry({ slug: `p${i}`, published_at: new Date(Date.UTC(2026, 0, 1 + i)).toISOString() }));
  const posts = feedPosts(many, "en");
  expect(posts).toHaveLength(20);
  expect(posts[0]!.slug).toBe("p29");
  expect(posts.at(-1)!.slug).toBe("p10");
});

test("the feed includes a declared custom type and links it at its URL pattern", () => {
  const model = modelWithEvent();
  const event = makeEntry({ type: "event", slug: "launch", title: "Launch", published_at: "2026-04-01T00:00:00Z" });
  expect(feedPosts([event], "en").map((item) => item.slug)).toEqual(["launch"]);
  const xml = rssXml([event], langs, "https://example.test/", "en", channel, undefined, model);
  expect(xml).toContain("<title>Launch</title>");
  expect(xml).toContain("<link>https://example.test/events/launch/</link>");
  expect(feedCacheTags("en", model)).toContain("list:event:en");
});

test("feedCacheTags includes the post list tag a publish purges", () => {
  expect(feedCacheTags("de")).toContain("list:post:de");
});

test("rssXml links a post configured as the home page at its language root", () => {
  const settings = { languages: { de: { home: { type: "post" as const, slug: "hallo" } } } };
  const xml = rssXml([makeEntry({ slug: "hallo", lang: "de" })], langs, "https://example.test/", "de", channel, settings);
  expect(xml).toContain('<guid isPermaLink="true">https://example.test/de/</guid>');
  expect(xml).not.toContain("/de/blog/hallo/");
});

test("rssXml leaves out entries of a type without pages of its own", () => {
  const event = makeEntry({ type: "event", slug: "meetup", title: "Meetup" });
  const xml = rssXml([event], langs, "https://example.test/", "en", channel, undefined, pagelessTypeModel());
  expect(xml).not.toContain("meetup");
  expect(xml).not.toContain("<item>");
  expect(xml).not.toContain("<link>https://example.test/</link>");
});

test("a feed reads every type with pages but the page type", () => {
  expect(feedTypes()).toEqual(["post"]);
  expect(feedTypes(modelWithEvent())).toEqual(["post", "event"]);
  expect(feedTypes(pagelessTypeModel())).toEqual(["post"]);
});

test("rssXml links and guid use the canonical encoded spelling of a Unicode slug", () => {
  const xml = rssXml([makeEntry({ slug: "שלום-עולם" })], langs, "https://example.test/", "en", channel);
  expect(xml).toContain("<link>https://example.test/blog/%D7%A9%D7%9C%D7%95%D7%9D-%D7%A2%D7%95%D7%9C%D7%9D/</link>");
  expect(xml).toContain("<guid isPermaLink=\"true\">https://example.test/blog/%D7%A9%D7%9C%D7%95%D7%9D-%D7%A2%D7%95%D7%9C%D7%9D/</guid>");
  expect(xml).not.toContain("שלום");
});
