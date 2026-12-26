import { expect, test } from "bun:test";
import { previewedPath, previewHref, previewLinks } from "./theme-preview";

const base = "/preview/lp_x/site/";
const site = new URL("https://example.org/");

test("previewedPath takes the site's pages and no other address", () => {
  expect(previewedPath("")).toBe("/");
  expect(previewedPath("blog/hello/")).toBe("/blog/hello/");
  expect(previewedPath("he/שלום")).toBe(encodeURI("/he/שלום/"));
  // A page may have either word as its slug.
  expect(previewedPath("theme")).toBe("/theme/");
  expect(previewedPath("preview")).toBe("/preview/");
  for (const path of ["preview/pv_x", "preview/pv_x/site/", "theme/starter.css", "_astro/a.js", "_image", "sitemap.xml", "blog/feed.xml", "section-styles.json", "api/public/v1/settings"]) {
    expect(previewedPath(path), path).toBe("");
  }
});

// The front door reads the same list for the redirects of a preview.
test("links and the front door's redirects agree on what is a page", async () => {
  const list: { pages: string[]; not_pages: string[] } = await Bun.file(new URL("../../../api/internal/sitecache/testdata/preview-pages.json", import.meta.url)).json();
  expect(list.pages.length * list.not_pages.length).toBeGreaterThan(0);
  for (const path of list.pages) expect(previewHref(path, base, site), path).toBe(base + path.slice(1));
  for (const path of list.not_pages) expect(previewHref(path, base, site), path).toBe(path);
});

test("previewedPath checks the path a URL resolves to", () => {
  for (const path of ["x\\..\\_image", "x/../_image", "x\\..\\preview\\pv_x", "x/%2e%2e/preview/pv_x", "/\\preview/pv_x", ".//_image", "\\\\_image", "pre\tview/pv_x", "x\\..\\theme\\starter.css"]) {
    expect(previewedPath(path), path).toBe("");
  }
  expect(previewedPath("blog/../about")).toBe("/about/");
  expect(previewedPath("\\\\evil/about")).toBe("/evil/about/");
});

test("a link to a page stays in the preview however it is written", () => {
  for (const [href, path] of [
    ["/", ""],
    ["https://example.org", ""],
    ["/about/", "about/"],
    ["/about", "about/"],
    ["https://example.org/about/", "about/"],
    ["https://example.org/about", "about/"],
    ["http://EXAMPLE.org/about", "about/"],
    ["//example.org/about", "about/"],
    ["/blog/?page=2#top", "blog/?page=2#top"],
    ["/blog?page=2", "blog/?page=2"],
    ["/about#team", "about/#team"],
    ["https://example.org/search?q=a&lang=en#hits", "search/?q=a&lang=en#hits"],
    ["/he/שלום", encodeURI("he/שלום/")],
  ] as const) {
    expect(previewHref(href, base, site), href).toBe(base + path);
  }
});

test("a relative link leads where it does on the public page", () => {
  const from = new URL("https://example.org/blog/hello/");
  for (const [href, kept] of [
    ["../about/", `${base}blog/about/`],
    ["../../about/", `${base}about/`],
    ["../../../../about", `${base}about/`],
    ["more/?a=1#b", `${base}blog/hello/more/?a=1#b`],
    ["./", `${base}blog/hello/`],
    ["price.pdf", "https://example.org/blog/hello/price.pdf"],
    ["../../preview/pv_x/", "https://example.org/preview/pv_x/"],
    ["../..//evil.example/x.pdf", "https://example.org//evil.example/x.pdf"],
    ["#top", "#top"],
    ["", ""],
  ] as const) {
    expect(previewHref(href, base, from), href).toBe(kept);
  }
  expect(previewHref("../about/", base, site)).toBe(`${base}about/`);
});

test("links to other sites, files and places on the page are left alone", () => {
  for (const href of [
    "//evil.example/", "https://example.com/", "https://example.com/about", "https://example.org.evil.example/about/", "https://example.org:8443/about/", "ftp://example.org/price.pdf", "ftp://example.org/about/", "mailto:a@example.com", "tel:+15550100",
    "/media/a.pdf", "https://example.org/media/a.pdf", "/feed.xml", "/preview/pv_x/", "#content", "?page=2", "https://", "http://[",
  ]) {
    expect(previewHref(href, base, site), href).toBe(href);
  }
});

test("a long text in an attribute does not hold up the page", () => {
  const link = (href: string) => `<img alt="${"<a ".repeat(10_000)}"><a href="${href}">About</a>`;
  const started = performance.now();
  expect(previewLinks(link("/about"), base, site) === link(`${base}about/`)).toBe(true);
  expect(performance.now() - started).toBeLessThan(200);
});

test("text in an attribute is never taken for a link", () => {
  for (const html of [
    '<img alt="x <a href=" title="a onload=alert(1) b">',
    `<img alt='x <a href="about/' title="b">`,
    '<img alt="<form action=" title="about/">',
    '<p title="> <a href="><b title="about/">',
    '<a title=" href=" class="about/">About</a>',
  ]) {
    expect(previewLinks(html, base, site), html).toBe(html);
  }
  expect(previewLinks('<img alt="<a href="><A class="b" HREF="/about/">', base, site)).toBe(`<img alt="<a href="><A class="b" HREF="${base}about/">`);
});

test("previewLinks reads an attribute however it is quoted", () => {
  for (const [html, kept] of [
    ["<a href='/about/' class='b'>", `<a href="${base}about/" class='b'>`],
    ['<a class="b" href = "/about/">', `<a class="b" href = "${base}about/">`],
    ["<a href=/about/ class=b>", `<a href="${base}about/" class=b>`],
    ["<form action='/search/'>", `<form action="${base}search/">`],
    ["<a href=/about\u00a0us/>", `<a href="${base}about%C2%A0us/">`],
    ['<a href="/search?q=one&#x26;lang=en">', `<a href="${base}search/?q=one&amp;lang=en">`],
    ['<a href="/search?q=one&#038;lang=en&AMP=1">', `<a href="${base}search/?q=one&amp;lang=en&amp;AMP=1">`],
    ['<a href="&#47;about&#X2F;">', `<a href="${base}about/">`],
    ['<a href="/search?q=caf&eacute;">', `<a href="${base}search/?q=caf%C3%A9">`],
    ['<a href="&sol;about&sol;">', `<a href="${base}about/">`],
    ['<a href="https&colon;//example.org/about/">', `<a href="${base}about/">`],
    ['<a href="/search?a=1&copy=2&lt=3">', `<a href="${base}search/?a=1&amp;copy=2&amp;lt=3">`],
    [`<a href=/about/"/onload=alert(1)/">`, `<a href=/about/"/onload=alert(1)/">`],
    ['<a data-href="/about/" name="href">', '<a data-href="/about/" name="href">'],
  ] as const) {
    expect(previewLinks(html, base, site), html).toBe(kept);
  }
});

test("previewLinks rewrites the links and forms of a page and nothing else", () => {
  const page = (blog: string, about: string, search: string) =>
    `<link href="/theme/starter.css"><a class="b" href="${blog}">Blog</a><img src="/a/"><a href="/a.pdf">PDF</a><a title="1 > 0" href="${about}">About</a><form role="search" action="${search}" method="get"><a href="https://example.com/?a=1&amp;b=2">Other</a>`;
  expect(previewLinks(page("/blog/", "https://example.org/about?a=1&#38;b=2", "/search/"), base, site)).toBe(page(`${base}blog/`, `${base}about/?a=1&amp;b=2`, `${base}search/`));
  // An escaped apostrophe is not a fragment.
  expect(previewLinks('<a href="/it&#39;s">', base, site)).toBe(`<a href="${base}it's/">`);
});
