import { expect, test } from "bun:test";
import { previewedPath, previewHref, previewLinks } from "./theme-preview";

const base = "/preview/lp_x/site/";

test("previewedPath takes the site's pages and no other address", () => {
  expect(previewedPath("")).toBe("/");
  expect(previewedPath("blog/hello/")).toBe("/blog/hello/");
  expect(previewedPath("he/שלום")).toBe("/he/שלום/");
  for (const path of ["preview/pv_x", "preview/pv_x/site/", "theme/starter.css", "_astro/a.js", "_image", "sitemap.xml", "blog/feed.xml", "section-styles.json"]) {
    expect(previewedPath(path), path).toBe("");
  }
});

test("links to the site's pages stay in the preview and every other link is left alone", () => {
  expect(previewHref("/", base)).toBe(base);
  expect(previewHref("/blog/?page=2#top", base)).toBe(`${base}blog/?page=2#top`);
  for (const href of ["//evil.example/", "https://example.com/", "#content", "mailto:a@example.com", "/media/a.pdf", "/feed.xml", "/preview/pv_x/"]) {
    expect(previewHref(href, base), href).toBe(href);
  }
  expect(previewLinks('<link href="/theme/starter.css"><a class="b" href="/blog/">Blog</a><img src="/a/"><a href="/a.pdf">PDF</a><form role="search" action="/search/" method="get">', base)).toBe(
    `<link href="/theme/starter.css"><a class="b" href="${base}blog/">Blog</a><img src="/a/"><a href="/a.pdf">PDF</a><form role="search" action="${base}search/" method="get">`,
  );
});
