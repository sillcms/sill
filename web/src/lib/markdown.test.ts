import { describe, expect, test } from "bun:test";
import { modelWithEvent, textField } from "../../test/content-model";
import { expectSimilarWork } from "../test-utils";
import type { Entry, PTBlock } from "./cms";
import { entryMarkdown, htmlPathForMirror, markdownMirrorPath, portableTextMarkdown } from "./markdown";

const textBlock = (text: string, extra: Partial<PTBlock> = {}): PTBlock => ({
  _type: "block",
  children: [{ _type: "span", text }],
  ...extra,
});

test("writes YAML frontmatter with strings safely quoted", () => {
  const entry: Entry = {
    id: "entry-id",
    type: "post",
    slug: "hello",
    lang: "en",
    translation_group: "group-id",
    title: 'A "quoted" title',
    body: [textBlock("Hello")],
    seo: { description: "Line one\nLine two" },
    published_at: "2026-01-02T03:04:05Z",
    updated_at: "2026-01-03T04:05:06Z",
  };
  const markdown = entryMarkdown(entry, "https://example.test/blog/hello/", "https://example.test/");
  expect(markdown.startsWith(`---
title: "A \\"quoted\\" title"
description: "Line one\\nLine two"
lang: "en"
canonical: "https://example.test/blog/hello/"
date: "2026-01-02T03:04:05Z"
updated: "2026-01-03T04:05:06Z"
---

Hello
`)).toBe(true);
});

test("lists public custom fields in a custom type's Markdown copy and omits admin-only ones", () => {
  const venue = { ...textField("venue", "Venue") };
  const secret = { ...textField("secret", "Secret"), admin_only: true };
  const typeDef = modelWithEvent([venue, secret]).types.find((type) => type.key === "event");
  const entry: Entry = {
    id: "entry-id",
    type: "event",
    slug: "launch",
    lang: "en",
    translation_group: "group-id",
    title: "Launch",
    body: [textBlock("Body")],
    fields: { venue: "Vitus", secret: "hidden" },
    seo: {},
    updated_at: "2026-01-03T04:05:06Z",
  };
  const markdown = entryMarkdown(entry, "https://example.test/events/launch/", "https://example.test/", typeDef);
  expect(markdown).toContain("## Fields\n\n- **Venue:** Vitus");
  expect(markdown).not.toContain("hidden");
  expect(markdown).toContain("Body\n");
});

test("escapes markdown-significant characters in ordinary text", () => {
  expect(portableTextMarkdown([textBlock("# Hello *world* [x] <y> & entities!")])).toBe(
    "\\# Hello \\*world\\* \\[x\\] \\<y\\> & entities!\n",
  );
});

test("leaves ordinary prose punctuation alone", () => {
  expect(portableTextMarkdown([textBlock("Hello world. See e.g. 3.5 - (fine) | a=b + c")])).toBe(
    "Hello world. See e.g. 3.5 - (fine) | a=b + c\n",
  );
});

test("escapes block markers at a line start, entities and image syntax", () => {
  expect(portableTextMarkdown([textBlock("1. not a list")])).toBe("1\\. not a list\n");
  expect(portableTextMarkdown([textBlock("- not a bullet")])).toBe("\\- not a bullet\n");
  expect(portableTextMarkdown([textBlock("&amp; and ![x]")])).toBe("\\&amp; and \\!\\[x\\]\n");
});

test("renders headings, emphasis, inline code and safe links", () => {
  const markdown = portableTextMarkdown([
    textBlock("Title", { style: "h2" }),
    {
      _type: "block",
      children: [
        { _type: "span", text: "bold", marks: ["strong"] },
        { _type: "span", text: " and " },
        { _type: "span", text: "emphasis", marks: ["em"] },
        { _type: "span", text: " and " },
        { _type: "span", text: "code*", marks: ["code"] },
        { _type: "span", text: " and " },
        { _type: "span", text: "link", marks: ["link1"] },
      ],
      markDefs: [{ _key: "link1", _type: "link", href: "https://example.test/?a=1&b=2" }],
    },
  ]);
  expect(markdown).toBe(
    "## Title\n\n**bold** and *emphasis* and `code*` and [link](https://example.test/?a=1&b=2)\n",
  );
});

test("neutralises unsafe link destinations", () => {
  const markdown = portableTextMarkdown([
    textBlock("click", {
      children: [{ _type: "span", text: "click", marks: ["bad"] }],
      markDefs: [{ _key: "bad", _type: "link", href: "javascript:alert(1)" }],
    }),
  ]);
  expect(markdown).toBe("[click](#)\n");
  expect(markdown).not.toContain("javascript:");
});

test("renders nested bullet and numbered lists with CommonMark indentation", () => {
  const markdown = portableTextMarkdown([
    textBlock("parent", { listItem: "bullet", level: 1 }),
    textBlock("child", { listItem: "bullet", level: 2 }),
    textBlock("grandchild", { listItem: "number", level: 3 }),
    textBlock("sibling", { listItem: "bullet", level: 1 }),
    textBlock("after"),
  ]);
  expect(markdown).toBe("- parent\n  - child\n    1. grandchild\n- sibling\n\nafter\n");
});

test("renders fenced code without escaping its contents", () => {
  const markdown = portableTextMarkdown([
    { _type: "code", language: "go", code: "fmt.Println(\"# no escaping\")\n```" },
  ]);
  expect(markdown).toBe("````go\nfmt.Println(\"# no escaping\")\n```\n````\n");
});

test("renders images with alt text and skips unsafe or unknown blocks", () => {
  const markdown = portableTextMarkdown([
    { _type: "image", alt: "A [diagram]", src: "/media/2026/01/diagram.png", width: 1200, height: 800 },
    { _type: "image", alt: "Lake", src: "/media/2026/01/lake.png", width: 1200, height: 800 },
    { _type: "image", alt: "bad", src: "javascript:alert(1)", width: 1200, height: 800 },
    { _type: "image", alt: "old shape", asset: { url: "/media/2026/01/old.png" } } as never,
    { _type: "mystery", children: [{ _type: "span", text: "must not appear" }] },
  ]);
  expect(markdown).toBe("![A \\[diagram\\]](/media/2026/01/diagram.png)\n\n![Lake](/media/2026/01/lake.png)\n");
});

test("image blocks in Markdown accept only the site's own media, in a column too", () => {
  const image = (alt: string, src: string) => ({ _type: "image", alt, src });
  const body = [
    image("Own", "https://site.test/media/a.png"),
    image("Other", "https://example.test/media/a.png"),
    { _type: "sectionColumns", columns: [{ blocks: [image("Column", "https://site.test/media/b.png"), image("Far", "https://example.test/media/b.png")] }] },
  ];
  expect(portableTextMarkdown(body, "https://site.test/")).toBe("![Own](https://site.test/media/a.png)\n\n![Column](https://site.test/media/b.png)\n");
});

test("the site's own origin matches however SITE_URL writes it", () => {
  const image = (src: string) => portableTextMarkdown([{ _type: "image", alt: "A", src }], "https://site.test");
  for (const src of ["https://Site.Test/media/a.png", "https://site.test:443/media/a.png"]) expect(image(src)).toBe(`![A](${src})\n`);
  for (const src of ["https://Site.Test/media/../admin/a.png", "https://site.test:8443/media/a.png", "https://site.test@example.test/media/a.png", "https://user@site.test/media/a.png"]) {
    expect(image(src)).toBe("");
  }
});

test("Markdown links to a phone number", () => {
  const body: PTBlock[] = [{ _type: "block", _key: "b", style: "normal", children: [{ _type: "span", text: "Call", marks: ["phone"] }], markDefs: [{ _key: "phone", _type: "link", href: "tel:+15550100" }] }];
  expect(portableTextMarkdown(body)).toBe("[Call](tel:+15550100)\n");
});

test("section images in Markdown accept only the site's own media", () => {
  const hero = (heading: string, src: string) => ({ _type: "sectionHero", heading, image: { src, alt: heading } });
  const body = [
    hero("Stored", "/media/2026/12/hero.png"),
    hero("Public", "https://site.test/media/2026/12/hero.png"),
    hero("External", "https://example.test/media/hero.png"),
    hero("Lookalike", "https://site.test.example.test/media/hero.png"),
    hero("Outside media", "https://site.test/admin/hero.png"),
    hero("Climbing", "https://site.test/media/../admin/hero.png"),
    hero("Mail", "mailto:editor@example.test"),
  ];
  expect(portableTextMarkdown(body, "https://site.test/")).toBe(
    "## Stored\n\n![Stored](/media/2026/12/hero.png)\n\n" +
      "## Public\n\n![Public](https://site.test/media/2026/12/hero.png)\n\n" +
      "## External\n\n## Lookalike\n\n## Outside media\n\n## Climbing\n\n## Mail\n",
  );
});

test("Markdown leaves out a section the page does not draw", () => {
  expect(portableTextMarkdown([{ _type: "sectionHero", heading: " ", subheading: "Orphan", image: { src: "/media/hero.png", alt: "Hero" } }])).toBe("");
});

test("entryMarkdown keeps a section image when the canonical address is on another site", () => {
  const body = [{ _type: "sectionHero", heading: "Hi", image: { src: "https://site.test/media/hero.png", alt: "Hero" } }];
  const entry: Entry = { id: "1", type: "page", lang: "en", slug: "hi", translation_group: "g", title: "Hi", body, seo: {}, updated_at: "2026-01-01T00:00:00Z" };
  expect(entryMarkdown(entry, "https://elsewhere.test/hi/", "https://site.test")).toContain("![Hero](https://site.test/media/hero.png)");
});

test("keeps hard line breaks inside paragraphs", () => {
  expect(portableTextMarkdown([textBlock("one\ntwo")])).toBe("one\\\ntwo\n");
});

test("maps entry paths to markdown mirrors and back", () => {
  expect(markdownMirrorPath("/")).toBe("/index.md");
  expect(markdownMirrorPath("/about/")).toBe("/about.md");
  expect(markdownMirrorPath("/blog/hello/")).toBe("/blog/hello.md");
  expect(markdownMirrorPath("/de/blog/hallo/")).toBe("/de/blog/hallo.md");
  expect(markdownMirrorPath("/de/")).toBe("/de.md");
  expect(htmlPathForMirror("/index.md")).toBe("/");
  expect(htmlPathForMirror("/de/blog/hallo.md")).toBe("/de/blog/hallo/");
  expect(htmlPathForMirror("/blog/")).toBe("");
});

test("keeps percent-encoded links and encodes only what breaks a destination", () => {
  const block: PTBlock = {
    _type: "block",
    markDefs: [{ _key: "l", _type: "link", href: "https://de.wikipedia.org/wiki/M%C3%BCnchen a" }],
    children: [{ _type: "span", text: "Munich", marks: ["l"] }],
  };
  expect(portableTextMarkdown([block])).toBe("[Munich](https://de.wikipedia.org/wiki/M%C3%BCnchen%20a)\n");
});

test("puts spaces outside emphasis and drops leading indentation", () => {
  const block: PTBlock = {
    _type: "block",
    children: [
      { _type: "span", text: "    bold ", marks: ["strong"] },
      { _type: "span", text: "and plain" },
    ],
  };
  expect(portableTextMarkdown([block])).toBe("**bold** and plain\n");
});

test("a page with slug index has no mirror", () => {
  expect(markdownMirrorPath("/index/")).toBe("");
  expect(markdownMirrorPath("/de/index/")).toBe("/de/index.md");
});

test("escapes a tilde fence so it cannot swallow the rest of the page", () => {
  expect(portableTextMarkdown([textBlock("~~~"), textBlock("after")])).toBe("\\~~~\n\nafter\n");
});

test("mirror paths map back only for real mirrors", () => {
  expect(htmlPathForMirror("/.md")).toBe("");
  expect(htmlPathForMirror("/about/.md")).toBe("");
  expect(htmlPathForMirror("/about.md")).toBe("/about/");
});

test("rejects link destinations with backslashes or control characters", () => {
  for (const href of ["/\\evil.example", "/\t/evil.example", "/\n/evil.example"]) {
    const markdown = portableTextMarkdown([
      textBlock("x", { children: [{ _type: "span", text: "x", marks: ["l"] }], markDefs: [{ _key: "l", _type: "link", href }] }),
    ]);
    expect(markdown).toBe("[x](#)\n");
  }
});

test("a style named after an Object property is not a heading", () => {
  expect(portableTextMarkdown([textBlock("Hi", { style: "constructor" })])).toBe("Hi\n");
});

test("block markers split across spans are still escaped", () => {
  const split = (...texts: string[]): PTBlock => ({ _type: "block", children: texts.map((text) => ({ _type: "span", text })) });
  expect(portableTextMarkdown([split("1", ". not a list")])).toBe("1\\. not a list\n");
  expect(portableTextMarkdown([split("", "- not a bullet")])).toBe("\\- not a bullet\n");
  expect(portableTextMarkdown([split("a\n2", ") not a list")])).toBe("a\\\n2\\) not a list\n");
});

test("an editor's focus keyword stays out of the Markdown copy even when an entry carries one", () => {
  const typeDef = modelWithEvent([textField("venue", "Venue")]).types.find((type) => type.key === "event");
  const carrying = {
    id: "entry-id",
    type: "event",
    slug: "launch",
    lang: "en",
    translation_group: "group-id",
    title: "Launch",
    body: [textBlock("Body")],
    fields: { venue: "Vitus", _focus_keyword: "zanzibar" },
    focus_keyword: "zanzibar",
    seo: {},
    updated_at: "2026-01-03T04:05:06Z",
  };
  const markdown = entryMarkdown(carrying, "https://example.test/events/launch/", "https://example.test/", typeDef);
  expect(markdown).toContain("Vitus");
  expect(markdown).not.toMatch(/zanzibar|focus_keyword/);
});

describe("the work for a text is in line with its length", () => {
  const size = 20_000;
  const code = (text: string): PTBlock => ({ _type: "code", code: text });
  const cases: [string, (text: string) => PTBlock, string][] = [
    ["spaces inside a text", textBlock, `a${" ".repeat(size)}a`],
    ["line separators inside a text", textBlock, `a${"\u2028".repeat(size)}a`],
    ["empty lines inside code", code, `a${"\n".repeat(size)}a`],
  ];
  test.each(cases)("%s", (_name, block, awkward) => {
    expectSimilarWork((text) => portableTextMarkdown([block(text)]), awkward, "word ".repeat(size / 5));
  });
});

test("escapes a block marker behind any kind of space or line end", () => {
  for (const space of ["\u00a0", "\u3000", "\u2028", "\u2029", "\u2028\u2028\u00a0"]) {
    expect(portableTextMarkdown([textBlock(`a\n${space}# b`)])).toBe(`a\\\n${space}\\# b\n`);
    expect(portableTextMarkdown([textBlock(`a\n${space}12. b`)])).toBe(`a\\\n${space}12\\. b\n`);
  }
});

test("drops only the empty lines at the end of code", () => {
  expect(portableTextMarkdown([{ _type: "code", code: "\n\na\n\nb \n\n" }])).toBe("```\n\n\na\n\nb \n```\n");
  expect(portableTextMarkdown([{ _type: "code", code: "\n\n" }])).toBe("```\n\n```\n");
});

test("nests lists as deep as the page does, whatever the stored level", () => {
  const blocks = Array.from({ length: 12 }, (_, index) => textBlock(`item ${index + 1}`, { listItem: "bullet", level: index + 1 }));
  const lines = portableTextMarkdown(blocks).trimEnd().split("\n");
  expect(lines.at(7)).toBe(`${" ".repeat(14)}- item 8`);
  expect(lines.at(11)).toBe(`${" ".repeat(14)}- item 12`);
});

test("writes a nested list item with very many lines", () => {
  const item = textBlock("a\n".repeat(1_000_000), { listItem: "bullet", level: 2 });
  expect(portableTextMarkdown([textBlock("first", { listItem: "bullet" }), item])).toStartWith("- first\n  - a\\\n    a\\\n");
});

test("a static export writes API media images in markdown root-relative", () => {
  const before = process.env.STATIC_MEDIA_COPIED;
  process.env.STATIC_MEDIA_COPIED = "1";
  try {
    const markdown = portableTextMarkdown([{ _type: "image", alt: "A lake", src: "http://localhost:4321/media/2026/01/lake.png", width: 1200, height: 800 }], "https://site.test/");
    expect(markdown).toBe("![A lake](/media/2026/01/lake.png)\n");
  } finally {
    if (before === undefined) delete process.env.STATIC_MEDIA_COPIED;
    else process.env.STATIC_MEDIA_COPIED = before;
  }
});
