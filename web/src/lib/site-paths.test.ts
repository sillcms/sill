// The same cases pin the Go copies of these rules (api/internal/redirects/sitepaths_test.go),
// which the cdn publisher uses to purge by URL.
import { expect, test } from "bun:test";
import cases from "../../test/site-paths.json";
import { builtinContentModel, type Language } from "./cms";
import { feedPath } from "./feed";
import { markdownMirrorPath } from "./markdown";
import { PAGE_SIZE, pagedPath } from "./pagination";
import { blogPath, entryPath, homePath, termPath } from "./paths";

const langs: Language[] = cases.languages.map((lang) => ({ ...lang, direction: lang.direction === "rtl" ? "rtl" : "ltr" }));

test("shared site path cases match the web path rules", () => {
  expect(PAGE_SIZE).toBe(cases.page_size);
  for (const c of cases.entries) {
    const type = c.type === "post" ? "post" : "page";
    const settings = c.homepage ? { languages: { [c.lang]: { home: { type, slug: c.slug } } } } : undefined;
    expect(entryPath({ type, slug: c.slug, lang: c.lang }, langs, settings)).toBe(c.path);
  }
  for (const c of cases.terms) expect(termPath(c, langs, { ...builtinContentModel, taxonomies: cases.taxonomies })).toBe(c.path);
  for (const c of cases.homes) expect(homePath(c.lang, langs)).toBe(c.path);
  for (const c of cases.blogs) expect(blogPath(c.lang, langs)).toBe(c.path);
  for (const c of cases.paged) expect(pagedPath(c.base, c.page)).toBe(c.path);
  for (const c of cases.feeds) expect(feedPath(c.lang)).toBe(c.path);
  for (const c of cases.mirrors) expect(markdownMirrorPath(c.path)).toBe(c.mirror);
});
