import { describe, expect, test } from "bun:test";
import type { PTBlock } from "./cms";
import { globalLinks, globalText, resolveGlobals, usesGlobals } from "./globals";
import { toHTML } from "./portabletext";

const callUs = (key: string): PTBlock => ({
  _type: "block",
  _key: "b1",
  style: "normal",
  markDefs: [{ _type: "global", _key: "g1", key }],
  children: [
    { _type: "span", text: "Call ", marks: [] },
    { _type: "span", text: key, marks: ["g1", "strong"] },
    { _type: "span", text: " today.", marks: [] },
  ],
});

describe("resolveGlobals", () => {
  test("shows the current value in place of the inserted global", () => {
    const html = toHTML(resolveGlobals([callUs("phone")], { phone: "555 0100" }));
    expect(html).toBe("<p>Call <strong>555 0100</strong> today.</p>");
  });

  test("a deleted or private global shows nothing and does not throw", () => {
    expect(toHTML(resolveGlobals([callUs("gone")], {}))).toBe("<p>Call  today.</p>");
  });

  test("a link global becomes a link to its address", () => {
    const html = toHTML(resolveGlobals([callUs("booking")], { booking: { label: "Book a visit", href: "https://example.com/book" } }));
    expect(html).toBe('<p>Call <strong><a href="https://example.com/book">Book a visit</a></strong> today.</p>');
  });

  test("values are escaped like any other text", () => {
    expect(toHTML(resolveGlobals([callUs("phone")], { phone: "<script>" }))).toBe("<p>Call <strong>&lt;script&gt;</strong> today.</p>");
  });

  test("text blocks inside sections are resolved too", () => {
    const section: PTBlock = { _type: "sectionColumns", _key: "s1", columns: [{ body: [callUs("phone")] }] };
    expect(usesGlobals([section])).toBe(true);
    const [resolved] = resolveGlobals([section], { phone: "555 0100" });
    expect(JSON.stringify(resolved)).toContain('"text":"555 0100"');
  });

  test("a body without globals is not marked as using them", () => {
    expect(usesGlobals([{ _type: "block", markDefs: [{ _type: "link", _key: "l", href: "/x" }], children: [] }])).toBe(false);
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
