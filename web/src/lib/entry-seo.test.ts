// The same cases pin the Go copy of these rules (api/internal/seocheck), which
// the admin site check uses to flag what a page serves.
import { expect, test } from "bun:test";
import cases from "../../test/entry-seo.json";
import type { Entry, Language, SiteSettings } from "./cms";
import { llmsText } from "./llms";
import { resolveEntrySeo } from "./seo";
import { hasNoindex } from "./sitemap";
import { siteNameFor } from "./site";

test("shared entry SEO cases match the web SEO rules", () => {
  expect(cases.cases.length).toBeGreaterThan(0);
  for (const c of cases.cases) {
    const type = c.entry.type === "post" ? "post" : "page";
    const cover = c.entry.cover_url ? { id: "cover", url: c.entry.cover_url, mime: "image/png", alt: "" } : null;
    const entry: Pick<Entry, "type" | "lang" | "title" | "seo" | "excerpt" | "cover"> = { type, lang: c.entry.lang, title: c.entry.title, excerpt: c.entry.excerpt, seo: c.entry.seo, cover };
    const siteName = siteNameFor(c.settings, c.entry.lang, cases.site_name_fallback);
    const { noindex, ...want } = c.want;
    const got = resolveEntrySeo(entry, c.settings, siteName);
    const served = { title: got.title, description: got.description, robots: got.robots, og_image: got.og_image };
    expect({ name: c.name, ...served, noindex: hasNoindex(entry, c.settings) }).toEqual({ name: c.name, ...want, noindex });
  }
});

function fixtureLanguage(l: (typeof cases.llms.languages)[number]): Language {
  if (l.direction !== "ltr" && l.direction !== "rtl") throw new Error(`invalid language direction "${l.direction}"`);
  return { code: l.code, url_prefix: l.url_prefix, is_default: l.is_default, direction: l.direction };
}

test("the fixture builder rejects an invalid language direction", () => {
  expect(() => fixtureLanguage({ code: "en", url_prefix: "", is_default: true, direction: "sideways" })).toThrow('invalid language direction "sideways"');
});

test("shared llms.txt cases list the same entries as the renderer", () => {
  const langs: Language[] = cases.llms.languages.map(fixtureLanguage);
  for (const c of cases.llms.cases) {
    const entries: Entry[] = [];
    for (const group of c.entries) {
      for (let i = 1; i <= group.count; i++) {
        const slug = group.count > 1 ? `${group.slug}-${i}` : group.slug;
        // Index 1 is the newest.
        const publishedAt = new Date(Date.UTC(2026, 0, 1) - i * 60_000).toISOString();
        entries.push({
          id: `${group.lang}-${slug}`, type: group.type === "post" ? "post" : "page", slug, lang: group.lang, translation_group: slug,
          title: slug, body: [], seo: {}, published_at: publishedAt, updated_at: publishedAt,
        });
      }
    }
    const settings: SiteSettings = c.settings;
    const text = llmsText(entries, langs, "https://example.com", "Sill", "", settings);
    const listed = entries.filter((entry) => text.includes(`- [${entry.slug}](`)).map((entry) => entry.slug);
    const excluded: string[] = c.excluded;
    const want = entries.map((entry) => entry.slug).filter((slug) => !excluded.includes(slug));
    expect({ name: c.name, listed }).toEqual({ name: c.name, listed: want });
  }
});
