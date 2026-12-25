import { expect, spyOn, test } from "bun:test";
import { modelWithEvent, pagelessTypeModel, textField } from "../../test/content-model";
import type { Entry, Language, PTBlock } from "./cms";
import { languageSitemapXml } from "./sitemap";
import { languageName, llmsCacheTags, llmsFullByteLimit, llmsFullText, llmsText, sitemapMarkdown } from "./llms";

const langs: Language[] = [
  { code: "en", url_prefix: "", is_default: true, direction: "ltr" },
  { code: "de", url_prefix: "de", is_default: false, direction: "ltr" },
];

const site = "https://example.test/";

const textBlock = (text: string): PTBlock => ({
  _type: "block",
  children: [{ _type: "span", text }],
});

function makeEntry(overrides: Partial<Entry>): Entry {
  const type = overrides.type ?? "post";
  const slug = overrides.slug ?? "hello";
  const lang = overrides.lang ?? "en";
  const title = overrides.title ?? "Hello";
  return {
    id: overrides.id ?? `${type}-${lang}-${slug}`,
    type,
    slug,
    lang,
    translation_group: overrides.translation_group ?? `group-${lang}-${slug}`,
    title,
    body: overrides.body ?? [textBlock(`Body of ${title}`)],
    seo: overrides.seo ?? { description: `${title} description` },
    published_at: overrides.published_at ?? "2026-01-02T03:04:05Z",
    updated_at: overrides.updated_at ?? "2026-01-03T04:05:06Z",
  };
}

const home = makeEntry({
  type: "page",
  slug: "home",
  title: "Home",
  seo: { description: "A site about useful things." },
});
const about = makeEntry({
  type: "page",
  slug: "about",
  title: "About",
  seo: { description: "About the site." },
});
const hello = makeEntry({
  type: "post",
  slug: "hello",
  title: "Hello",
  seo: { description: "First post." },
});
const germanHome = makeEntry({
  type: "page",
  slug: "home",
  lang: "de",
  title: "Startseite",
  seo: { description: "German home." },
});
const germanPost = makeEntry({
  type: "post",
  slug: "hallo",
  lang: "de",
  title: "Hallo",
  seo: { description: "German post." },
});
const fixtures = [home, about, hello, germanHome, germanPost];

test("llms.txt has a site heading, summary, language sections and mirror links", () => {
  expect(llmsText(fixtures, langs, site, "Example Site")).toBe(`# Example Site

> A site about useful things.

## English

- [Home](https://example.test/index.md): A site about useful things.
- [About](https://example.test/about.md): About the site.
- [Hello](https://example.test/blog/hello.md): First post.

## German

- [Startseite](https://example.test/de.md): German home.
- [Hallo](https://example.test/de/blog/hallo.md): German post.
`);
});

test("the configured site description wins over the home page fallback", () => {
  const output = llmsText(fixtures, langs, site, "Example Site", "Configured summary");
  expect(output).toContain("> Configured summary\n");
  expect(output).not.toContain("> A site about useful things.\n");
});

test("link metadata is kept on one line and escaped as markdown", () => {
  const entry = makeEntry({
    title: "A [guide] with *markup*",
    seo: { description: "Line one\nLine two &amp; more" },
  });
  const output = llmsText([entry], [langs[0]!], site, "Example Site", "Summary");
  expect(output).toContain("- [A \\[guide\\] with \\*markup\\*](https://example.test/blog/hello.md): Line one Line two \\&amp; more\n");
});

test("llms.txt lists every page but only the newest fifty posts per language", () => {
  const posts = Array.from({ length: 55 }, (_, index) => makeEntry({
    slug: `post-${index}`,
    title: `Post ${index}`,
    published_at: new Date(Date.UTC(2026, 0, index + 1)).toISOString(),
  }));
  const output = llmsText([home, ...posts], [langs[0]!], site, "Example Site");
  expect(output).toContain("- [Post 54](https://example.test/blog/post-54.md): Post 54 description\n");
  expect(output).toContain("- [Post 5](https://example.test/blog/post-5.md): Post 5 description\n");
  expect(output).not.toContain("- [Post 4](https://example.test/blog/post-4.md)");
});

test("llms.txt gives each type its own fifty entries", () => {
  const many = (type: string) => Array.from({ length: 51 }, (_, index) => makeEntry({
    type,
    slug: `${type}-${index}`,
    title: `${type} ${index}`,
    published_at: new Date(Date.UTC(2026, 0, index + 1)).toISOString(),
  }));
  const output = llmsText([...many("post"), ...many("event")], langs.slice(0, 1), site, "Example Site", "Summary", undefined, modelWithEvent());
  for (const type of ["post", "event"]) {
    expect(output).toContain(`- [${type} 1](`);
    expect(output).not.toContain(`- [${type} 0](`);
  }
});

test("llms-full.txt contains entry markdown in language order separated by markdown rules", () => {
  const output = llmsFullText([germanPost, hello, home], langs, site);
  const english = output.indexOf(`title: "Hello"`);
  const german = output.indexOf(`title: "Hallo"`);
  const englishHome = output.indexOf(`title: "Home"`);
  expect(english).toBeGreaterThanOrEqual(0);
  expect(englishHome).toBeGreaterThan(english);
  expect(german).toBeGreaterThan(englishHome);
  expect(output).toContain(`canonical: "https://example.test/blog/hello/"`);
  expect(output).toContain("Body of Hello\n");
  expect(output).toContain(`\n---\n\n---\ntitle: "Hallo"`);
});

test("llms-full.txt stops at a whole entry inside the byte cap and says it was cut", () => {
  const longEntries = Array.from({ length: 3 }, (_, index) => makeEntry({
    slug: `long-${index}`,
    title: `Long ${index}`,
    body: [textBlock("x".repeat(180))],
  }));
  const output = llmsFullText(longEntries, [langs[0]!], site, 650);
  expect(new TextEncoder().encode(output).length).toBeLessThanOrEqual(650);
  expect(output).toContain(`title: "Long 0"`);
  expect(output).not.toContain(`title: "Long 1"`);
  expect(output.endsWith("Truncated: remaining entries omitted to stay under the 5 MB limit.\n")).toBe(true);
});

test("sitemap.md is a markdown index of mirror URLs per language", () => {
  expect(sitemapMarkdown(fixtures, langs, site)).toBe(`# Sitemap

## English

- [Home](https://example.test/index.md): A site about useful things.
- [About](https://example.test/about.md): About the site.
- [Hello](https://example.test/blog/hello.md): First post.

## German

- [Startseite](https://example.test/de.md): German home.
- [Hallo](https://example.test/de/blog/hallo.md): German post.
`);
});

test("llms indexes include a declared custom type at its own URL pattern", () => {
  const model = modelWithEvent([textField("venue", "Venue")]);
  const event = { ...makeEntry({ type: "event", slug: "launch", title: "Launch" }), fields: { venue: "Vitus" } };
  const list = llmsText([home, event], langs.slice(0, 1), site, "Example Site", "", undefined, model);
  expect(list).toContain("- [Launch](https://example.test/events/launch.md)");
  const full = llmsFullText([event], langs.slice(0, 1), site, llmsFullByteLimit, undefined, model);
  expect(full).toContain('canonical: "https://example.test/events/launch/"');
  expect(full).toContain("- **Venue:** Vitus");
  expect(sitemapMarkdown([event], langs.slice(0, 1), site, undefined, model)).toContain("https://example.test/events/launch.md");
  expect(llmsCacheTags(langs.slice(0, 1), model)).toContain("list:event:en");
});

test("cache tags cover the site and both entry lists in every language", () => {
  expect(llmsCacheTags(langs)).toEqual([
    "site",
    "list:post:en",
    "list:page:en",
    "list:post:de",
    "list:page:de",
  ]);
});

test("language names use readable English names with the code as fallback", () => {
  expect(languageName("en")).toBe("English");
  expect(languageName("de")).toBe("German");
});

test("llms-full.txt leaves out entries in a language that is not active", () => {
  const output = llmsFullText([hello, germanPost], [langs[0]!], site);
  expect(output).toContain(hello.title);
  expect(output).not.toContain(germanPost.title);
});

test("a site description that looks like a heading stays inside the summary quote", () => {
  const output = llmsText([], [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }], "https://example.test/", "Example", "## Forged");
  expect(output).toContain("> \\## Forged\n");
});

test("llms indexes leave out entries of a type without pages of its own", () => {
  const event = makeEntry({
    type: "event",
    slug: "meetup",
    title: "Meetup",
    seo: { canonical: "https://canonical.test/meetup" },
  });
  const model = pagelessTypeModel();
  expect(llmsText([event], langs, site, "Site", "", undefined, model)).not.toContain("Meetup");
  expect(llmsText([event], langs, site, "Site", "", { languages: {}, agent_settings: { surfaces: { markdown_copies: false } } }, model)).not.toContain("Meetup");
  expect(llmsFullText([event], langs, site, llmsFullByteLimit, undefined, model)).not.toContain("Meetup");
  expect(sitemapMarkdown([event], langs, site, undefined, model)).not.toContain("Meetup");
});

test("a home page that another entry replaced as home is in no index", () => {
  const model = modelWithEvent();
  const welcome = makeEntry({ type: "event", slug: "welcome", title: "Welcome" });
  const settings = { languages: { en: { site_name: "", tagline: "", description: "", home: { type: "event", slug: "welcome" } } } };
  const entries = [home, welcome];
  for (const text of [
    llmsText(entries, langs, site, "Site", "", settings, model),
    llmsFullText(entries, langs, site, undefined, settings, model),
    sitemapMarkdown(entries, langs, site, settings, model),
  ]) {
    expect(text).toContain("Welcome");
    expect(text).not.toContain("Home");
  }
  expect(llmsText(entries, langs, site, "Site", "", settings, model)).toContain("> Welcome description\n");
  const roots = languageSitemapXml(entries, langs, site, "en", { settings, model }).match(/<loc>https:\/\/example\.test\/<\/loc>/g);
  expect(roots).toHaveLength(1);
});

test("the writing brief stays out of llms.txt, llms-full.txt and the Markdown sitemap even when the settings carry it", () => {
  const settings = { writing_brief: "Say quokka", languages: { en: { site_name: "", tagline: "", description: "" } } };
  const entries = [makeEntry({ title: "Hello" })];
  for (const text of [
    llmsText(entries, langs, site, "Site", "", settings),
    llmsFullText(entries, langs, site, undefined, settings),
    sitemapMarkdown(entries, langs, site, settings),
  ]) {
    expect(text).toContain("Hello");
    expect(text).not.toMatch(/quokka|writing_brief/);
  }
});

test("llms-full.txt reads each entry it holds once and none behind the byte cap", () => {
  const read = new Set<string>();
  const entries = Array.from({ length: 200 }, (_, index) => {
    const entry = makeEntry({ slug: `entry-${index}` });
    return Object.defineProperty({ ...entry }, "body", { get: () => (read.add(entry.slug), entry.body) });
  });
  const encode = spyOn(TextEncoder.prototype, "encode");
  try {
    const output = llmsFullText(entries, langs.slice(0, 1), site, 20_000);
    const held = output.match(/^title: /gm)?.length ?? 0;
    expect(held).toBeGreaterThan(50);
    // One more may fit without the cut line behind it, and the next shows that there is more.
    expect(read.size).toBeLessThanOrEqual(held + 2);
    const measured = encode.mock.calls.reduce((sum, [text]) => sum + (text?.length ?? 0), 0);
    expect(measured).toBeLessThan(2 * output.length);
  } finally {
    encode.mockRestore();
  }
});
