import { expect, test } from "bun:test";
import type { PTBlock } from "./cms";
import { imageBlock, safeHref, toHTML } from "./portabletext";

const textBlock = (text: string, extra: Partial<PTBlock> = {}): PTBlock => ({
  _type: "block",
  children: [{ _type: "span", text }],
  ...extra,
});

test("escapes HTML text and link hrefs", () => {
  const html = toHTML([
    textBlock("<b>&\"'", {
      children: [{
        _type: "span",
        text: "<b>&\"'",
        marks: ["link1"],
      }],
      markDefs: [{ _key: "link1", _type: "link", href: "https://example.test/?a=1&b=2" }],
    }),
  ]);
  expect(html).toBe('<p><a href="https://example.test/?a=1&amp;b=2">&lt;b&gt;&amp;&quot;&#39;</a></p>');
});


test("a static export rewrites a media link on the media origin as root-relative", () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    const html = toHTML([
      textBlock("download", {
        children: [{ _type: "span", text: "download", marks: ["file"] }],
        markDefs: [{ _key: "file", _type: "link", href: "http://localhost:4321/media/2026/12/file.pdf?download=1" }],
      }),
    ]);
    expect(html).toBe('<p><a href="/media/2026/12/file.pdf?download=1">download</a></p>');
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
});

test("links to a phone number", () => {
  const html = toHTML([
    textBlock("call", {
      children: [{ _type: "span", text: "call", marks: ["phone"] }],
      markDefs: [{ _key: "phone", _type: "link", href: "tel:+15550100" }],
    }),
  ]);
  expect(html).toBe('<p><a href="tel:+15550100">call</a></p>');
});

// The tests of the API and the admin read the same file. The API leaves the
// refused ones out, so the site need not know them all.
test("links to every address the API lets through", async () => {
  const hrefs: { accepted: string[] } = await Bun.file(new URL("../../../api/internal/content/testdata/link-hrefs.json", import.meta.url)).json();
  expect(hrefs.accepted.length).toBeGreaterThan(0);
  expect(hrefs.accepted.filter((href) => safeHref(href) !== href)).toEqual([]);
});

test("neutralises javascript links", () => {
  const html = toHTML([
    textBlock("click", {
      children: [{ _type: "span", text: "click", marks: ["bad"] }],
      markDefs: [{ _key: "bad", _type: "link", href: "JavaScript:alert(1)" }],
    }),
  ]);
  expect(html).toBe('<p><a href="#">click</a></p>');
  expect(html).not.toContain("javascript:");
});

test("groups bullet and numbered lists and closes them", () => {
  const html = toHTML([
    textBlock("one", { listItem: "bullet" }),
    textBlock("two", { listItem: "bullet" }),
    textBlock("three", { listItem: "number" }),
    textBlock("after"),
  ]);
  expect(html).toBe("<ul><li>one</li><li>two</li></ul><ol><li>three</li></ol><p>after</p>");
});

test("nests lists by level inside the parent item", () => {
  const html = toHTML([
    textBlock("one", { listItem: "bullet", level: 1 }),
    textBlock("one.a", { listItem: "number", level: 2 }),
    textBlock("one.a.i", { listItem: "bullet", level: 3 }),
    textBlock("one.b", { listItem: "number", level: 2 }),
    textBlock("two", { listItem: "bullet", level: 1 }),
    textBlock("after"),
  ]);
  expect(html).toBe(
    "<ul><li>one<ol><li>one.a<ul><li>one.a.i</li></ul></li><li>one.b</li></ol></li><li>two</li></ul><p>after</p>",
  );
});

test("opens at most one list level per item, whatever the stored level", () => {
  expect(toHTML([textBlock("deep", { listItem: "bullet", level: 1e9 })])).toBe("<ul><li>deep</li></ul>");
  expect(toHTML([textBlock("nan", { listItem: "bullet", level: Number.NaN })])).toBe("<ul><li>nan</li></ul>");
  expect(toHTML([
    textBlock("one", { listItem: "bullet", level: 1 }),
    textBlock("jump", { listItem: "bullet", level: 3 }),
  ])).toBe("<ul><li>one<ul><li>jump</li></ul></li></ul>");
});

test("reports unknown blocks without rendering them", () => {
  const unknown: string[] = [];
  const html = toHTML([
    textBlock("before"),
    { _type: "image", children: [{ _type: "span", text: "not rendered" }] },
    textBlock("after"),
  ], (type) => unknown.push(type));
  expect(html).toBe("<p>before</p><p>after</p>");
  expect(unknown).toEqual(["image"]);
});

test("accepts sized media image blocks with alt text", () => {
  expect(imageBlock({ _type: "image", src: "/media/photo.jpg", alt: "A lake", width: 1200, height: 800 }, "https://cms.test"))
    .toEqual({ src: "/media/photo.jpg", alt: "A lake", width: 1200, height: 800 });
  expect(imageBlock({ _type: "image", src: "https://cms.test/media/photo.jpg", alt: "Remote", width: 600, height: 400 }, "https://cms.test"))
    .toEqual({ src: "https://cms.test/media/photo.jpg", alt: "Remote", width: 600, height: 400 });
});

test("skips unsafe or unsized image blocks", () => {
  expect(imageBlock({ _type: "image", src: "https://other.test/media/photo.jpg", width: 10, height: 10 }, "https://cms.test")).toBeNull();
  expect(imageBlock({ _type: "image", src: "/not-media/photo.jpg", width: 10, height: 10 }, "https://cms.test")).toBeNull();
  expect(imageBlock({ _type: "image", src: "/media/photo.jpg", width: 0, height: 10 }, "https://cms.test")).toBeNull();
});

test("rejects hrefs with backslashes or control characters", () => {
  for (const href of ["/\\evil.example", "/\t/evil.example", "/\x00/evil.example"]) {
    const html = toHTML([
      textBlock("x", { children: [{ _type: "span", text: "x", marks: ["l"] }], markDefs: [{ _key: "l", _type: "link", href }] }),
    ]);
    expect(html).toBe('<p><a href="#">x</a></p>');
  }
});

test("marks and styles named after Object properties render as plain text", () => {
  expect(toHTML([textBlock("x", { children: [{ _type: "span", text: "x", marks: ["constructor", "toString"] }] })])).toBe("<p>x</p>");
  expect(toHTML([textBlock("x", { style: "constructor" })])).toBe("<p>x</p>");
});

test("renders nothing of an imported HTML block", () => {
  // The public API already drops these blocks; the renderer must not draw one
  // that slips through either.
  const imported = { _type: "importedHtml", html: "<script>leak()</script>", blockName: "core/html" };
  const seen: string[] = [];
  const html = toHTML([textBlock("Kept"), imported, textBlock("After")], (type) => seen.push(type));
  expect(html).toBe("<p>Kept</p><p>After</p>");
  expect(seen).toEqual(["importedHtml"]);
});

test("a static export rewrites a media link on the API origin as root-relative", () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    const html = toHTML([
      textBlock("download", {
        children: [{ _type: "span", text: "download", marks: ["file"] }],
        markDefs: [{ _key: "file", _type: "link", href: "http://localhost:8795/media/2026/12/file.pdf?download=1" }],
      }),
    ]);
    expect(html).toBe('<p><a href="/media/2026/12/file.pdf?download=1">download</a></p>');
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
});
