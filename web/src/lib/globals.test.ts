import { describe, expect, test } from "bun:test";
import type { PTBlock } from "./cms";
import { globalLinks, globalsLoader, globalText, resolveGlobals, usesGlobals, type GlobalsLocals } from "./globals";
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

  test("two inserts of one link global get separate link definitions", () => {
    const block: PTBlock = { ...callUs("booking"), children: [{ _type: "global", _key: "a", key: "booking" }, { _type: "global", _key: "b", key: "booking" }] };
    const [resolved] = resolveGlobals([block], { booking: { label: "Book", href: "https://example.com/book" } });
    expect(resolved?.markDefs?.map((def) => def._key)).toEqual(["a-link", "b-link"]);
  });

  test("a body without globals is not marked as using them", () => {
    expect(usesGlobals([{ _type: "block", markDefs: [{ _type: "link", _key: "l", href: "/x" }], children: [] }])).toBe(false);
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
