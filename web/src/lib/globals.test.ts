import { describe, expect, test } from "bun:test";
import type { Entry, PTBlock } from "./cms";
import { globalLinks, globalsLoader, globalText, resolveGlobals, usesGlobals, withGlobals, type GlobalsLocals } from "./globals";
import { entryMarkdown, portableTextMarkdown } from "./markdown";
import { toHTML } from "./portabletext";

const callUs = (key: string): PTBlock => ({
  _type: "block",
  _key: "b1",
  style: "normal",
  markDefs: [],
  children: [{ _type: "span", text: "Call ", marks: [] }, { _type: "global", _key: "g1", key }, { _type: "span", text: " today.", marks: [] }],
});

describe("resolveGlobals", () => {
  test("shows the current value in place of the inserted global", () => {
    const html = toHTML(resolveGlobals([callUs("phone")], { phone: "555 0100" }));
    expect(html).toBe("<p>Call 555 0100 today.</p>");
  });

  test("a deleted or private global shows nothing and does not throw", () => {
    expect(toHTML(resolveGlobals([callUs("gone")], {}))).toBe("<p>Call  today.</p>");
  });

  test("a link global becomes a link to its address", () => {
    const html = toHTML(resolveGlobals([callUs("booking")], { booking: { label: "Book a visit", href: "https://example.com/book" } }));
    expect(html).toBe('<p>Call <a href="https://example.com/book">Book a visit</a> today.</p>');
  });

  test("values are escaped like any other text", () => {
    expect(toHTML(resolveGlobals([callUs("phone")], { phone: "<script>" }))).toBe("<p>Call &lt;script&gt; today.</p>");
  });

  test("text blocks inside sections are resolved too", () => {
    const section: PTBlock = { _type: "sectionColumns", _key: "s1", columns: [{ body: [callUs("phone")] }] };
    expect(usesGlobals([section])).toBe(true);
    const [resolved] = resolveGlobals([section], { phone: "555 0100" });
    expect(JSON.stringify(resolved)).toContain('"text":"555 0100"');
  });

  test("an image global shows nothing in a sentence", () => {
    expect(toHTML(resolveGlobals([callUs("logo")], { logo: { src: "/media/logo.png", alt: "Logo" } }))).toBe("<p>Call  today.</p>");
  });

  test("every insert of a link global gets a name of its own, new in each render and never on the page", () => {
    const block: PTBlock = { ...callUs("booking"), children: [{ _type: "global", _key: "a", key: "booking" }, { _type: "global", _key: "b", key: "booking" }] };
    const render = () => resolveGlobals([block, block], { booking: { label: "Book", href: "https://example.com/book" } });
    const [first, second] = [render(), render()];
    const names = [first, second].flatMap((body) => body.flatMap((filled) => filled.markDefs?.map((def) => def._key) ?? []));
    expect(new Set(names).size).toBe(8);
    expect(toHTML(first)).toBe(toHTML(second));
    const copy = portableTextMarkdown(first, "https://example.test/");
    expect(copy).toBe(portableTextMarkdown(second, "https://example.test/"));
    for (const name of names) expect(toHTML(first) + toHTML(second) + copy).not.toContain(name);
  });

  test("a link global leads to its own address, whatever the other links of the text are called", () => {
    const block: PTBlock = {
      ...callUs("booking"),
      markDefs: [{ _type: "link", _key: "g1-link", href: "/about/" }],
      children: [{ _type: "span", text: "About", marks: ["g1-link"] }, { _type: "global", _key: "g1", key: "booking" }, { _type: "global", _key: "g2", key: "map" }],
    };
    const html = toHTML(resolveGlobals([block], { booking: { label: "Book", href: "/book/" }, map: { label: "Map", href: "/map/" } }));
    expect(html).toBe('<p><a href="/about/">About</a><a href="/book/">Book</a><a href="/map/">Map</a></p>');
  });

  test("a body stored with more globals than a save accepts shows the first 1,000 of them", () => {
    const inserted = Array.from({ length: 600 }, () => ({ _type: "global" as const, key: "phone" }));
    const block: PTBlock = { _type: "block", children: [...inserted, { _type: "span", text: "end", marks: [] }] };
    const columns: PTBlock = { _type: "sectionColumns", columns: [{ blocks: [block] }] };
    const [first, section] = resolveGlobals([block, columns], { phone: "x" });
    expect(toHTML(first ? [first] : [])).toBe(`<p>${"x".repeat(600)}end</p>`);
    expect(JSON.stringify(section).match(/"text":"x"/g)).toHaveLength(400);
    expect(JSON.stringify(section)).toContain('"text":"end"');
  });

  test("the values filled into one body stop at 2 MiB, sections included", () => {
    const long = "é".repeat(256 * 1024);
    const ref = (key: string) => ({ _type: "global" as const, key });
    const end = { _type: "span" as const, text: "end", marks: [] };
    const block: PTBlock = { _type: "block", children: [ref("long"), ref("long"), end] };
    const columns: PTBlock = { _type: "sectionColumns", columns: [{ blocks: [{ _type: "block", children: [ref("long"), ref("booking"), ref("long"), ref("phone"), end] }] }] };
    const [first, section] = resolveGlobals([block, columns], { long, phone: "555 0100", booking: { label: "Book", href: "/book" } });
    expect(first?.children).toHaveLength(3);
    expect(JSON.stringify(section).split(long)).toHaveLength(2);
    expect(JSON.stringify(section)).toContain('"href":"/book"');
    expect(JSON.stringify(section)).not.toContain("555 0100");
    expect(JSON.stringify(section)).toContain('"text":"end"');

    const full = resolveGlobals([{ _type: "block", children: Array.from({ length: 5 }, () => ref("long")) }], { long });
    expect(full[0]?.children).toHaveLength(4);
  });

  test("the address of a link counts for the 2 MiB", () => {
    const booking = { label: "Book", href: `/${"a".repeat(512 * 1024 - 5)}` };
    const refs = Array.from({ length: 5 }, () => ({ _type: "global" as const, key: "booking" }));
    const [resolved] = resolveGlobals([{ _type: "block", children: refs }], { booking });
    expect(resolved?.children).toHaveLength(4);
    expect(resolved?.markDefs).toHaveLength(4);
  });

  test("a body without globals is not marked as using them", () => {
    expect(usesGlobals([{ _type: "block", markDefs: [{ _type: "link", _key: "l", href: "/x" }], children: [] }])).toBe(false);
  });

  test("the markdown copy follows a public value turning hidden", async () => {
    const entry: Entry = {
      id: "entry-id",
      type: "page",
      slug: "contact",
      lang: "en",
      translation_group: "group-id",
      title: "Contact",
      body: [callUs("phone")],
      seo: {},
      updated_at: "2026-01-02T03:04:05Z",
    };
    const answers = [{ phone: "555 0100" }, {}];
    const original = globalThis.fetch;
    globalThis.fetch = Object.assign(async () => Response.json({ data: answers.shift() ?? {} }), { preconnect: original.preconnect });
    try {
      const visible = await withGlobals(entry, {});
      expect(entryMarkdown(visible, "https://example.test/contact/", "https://example.test/")).toContain("Call 555 0100 today.");
      const hidden = await withGlobals(entry, {});
      const markdown = entryMarkdown(hidden, "https://example.test/contact/", "https://example.test/");
      expect(markdown).not.toContain("555 0100");
      expect(markdown).not.toContain("{phone}");
    } finally {
      globalThis.fetch = original;
    }
  });
});

describe("globalsLoader", () => {
  test("a server request fetches each language once for the route and its layout", async () => {
    const fetched: string[] = [];
    const load = globalsLoader(async (lang) => {
      fetched.push(lang);
      return { phone: "555 0100" };
    }, false);
    const locals: GlobalsLocals = {};
    await Promise.all([load("en", locals), load("en", locals), load("he", locals)]);
    expect(fetched).toEqual(["en", "he"]);
    await load("en", {});
    expect(fetched).toEqual(["en", "he", "en"]);
  });
});

describe("theme helpers", () => {
  test("ignore values of the wrong shape", () => {
    expect(globalText({ phone: 5 }, "phone")).toBe("");
    expect(globalLinks({ social_links: [{ label: "Mastodon", href: "https://m.example" }, { label: 1 }] }, "social_links")).toEqual([
      { label: "Mastodon", href: "https://m.example" },
    ]);
  });
});
