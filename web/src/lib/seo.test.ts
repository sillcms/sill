import { expect, test } from "bun:test";
import type { Entry, SiteSettings } from "./cms";
import { entryRobots, resolveEntrySeo } from "./seo";

const entry: Entry = {
  id: "entry-1",
  type: "post",
  slug: "hello",
  lang: "en",
  translation_group: "group-1",
  title: "Hello",
  body: [],
  seo: {},
  updated_at: "2026-01-01T00:00:00Z",
};

const settings: SiteSettings = {
  seo_templates: {
    title: "Archive %title%",
    description: "Archive description",
    post: { title: "%title% | %site%", noindex: true },
    page: { description: "About %title%" },
  },
  default_share_image: "/media/share.png",
  languages: { en: { description: "Notes on things" }, de: {} },
};

test("entryRobots uses the type default only when the entry has no robots value", () => {
  expect(entryRobots(entry, settings)).toBe("noindex");
  expect(entryRobots({ ...entry, seo: { robots: "index, follow" } }, settings)).toBe("index, follow");
  expect(entryRobots({ ...entry, type: "page" }, settings)).toBe("");
  expect(entryRobots(entry, undefined)).toBe("");
});

test("resolveEntrySeo applies the type template, then the language default description", () => {
  expect(resolveEntrySeo(entry, settings, "My Site")).toEqual({
    title: "Hello | My Site",
    description: "Notes on things",
    robots: "noindex",
    og_image: "/media/share.png",
  });
  const page = { ...entry, type: "page" as const };
  expect(resolveEntrySeo(page, settings, "My Site")).toMatchObject({ title: "Hello", description: "About Hello", robots: "" });
  expect(resolveEntrySeo({ ...page, lang: "de", seo: { description: "Eigene" } }, settings, "Seite").description).toBe("Eigene");
});

test("resolveEntrySeo keeps the entry's own values over every default", () => {
  const own = { ...entry, seo: { title: "Own title", description: "Own description", robots: "index", og_image: "/media/own.png", canonical: "https://x.test/" } };
  expect(resolveEntrySeo(own, settings, "My Site")).toEqual(own.seo);
});

test("resolveEntrySeo ignores the archive-wide templates", () => {
  const seo = resolveEntrySeo({ ...entry, lang: "de" }, { languages: {}, seo_templates: { title: "Archive %title%", description: "Archive description" } }, "Site");
  expect(seo).toEqual({ title: "Hello", description: "", robots: "", og_image: "" });
});

test("resolveEntrySeo falls back to the excerpt and the cover", () => {
  const withExtras = { ...entry, excerpt: "A short summary", cover: { id: "c", url: "https://example.test/media/c.png", mime: "image/png", alt: "" } };
  expect(resolveEntrySeo(withExtras, settings, "My Site")).toMatchObject({
    description: "A short summary",
    og_image: "https://example.test/media/c.png",
  });
  const page = { ...withExtras, type: "page" as const };
  const templated = { ...settings, seo_templates: { page: { description: "%description% (%site%)" } } };
  expect(resolveEntrySeo(page, templated, "My Site").description).toBe("A short summary (My Site)");
  const own = { ...withExtras, seo: { description: "Own", og_image: "/media/own.png" } };
  expect(resolveEntrySeo(own, settings, "My Site")).toMatchObject({ description: "Own", og_image: "/media/own.png" });
});
