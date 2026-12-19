// The same cases pin the Go copy of these rules (api/internal/seocheck), which
// the admin site check uses to flag what a page serves.
import { expect, test } from "bun:test";
import cases from "../../test/entry-seo.json";
import type { Entry } from "./cms";
import { resolveEntrySeo } from "./seo";
import { hasNoindex } from "./sitemap";

test("shared entry SEO cases match the web SEO rules", () => {
  expect(cases.cases.length).toBeGreaterThan(0);
  for (const c of cases.cases) {
    const type = c.entry.type === "post" ? "post" : "page";
    const cover = c.entry.cover_url ? { id: "cover", url: c.entry.cover_url, mime: "image/png", alt: "" } : null;
    const entry: Pick<Entry, "type" | "lang" | "title" | "seo" | "excerpt" | "cover"> = { type, lang: c.entry.lang, title: c.entry.title, excerpt: c.entry.excerpt, seo: c.entry.seo, cover };
    const siteName = c.settings.languages.en.site_name;
    const { noindex, ...want } = c.want;
    const got = resolveEntrySeo(entry, c.settings, siteName);
    const served = { title: got.title, description: got.description, robots: got.robots, og_image: got.og_image };
    expect({ name: c.name, ...served, noindex: hasNoindex(entry, c.settings) }).toEqual({ name: c.name, ...want, noindex });
  }
});
