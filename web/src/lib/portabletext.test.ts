import { expect, test } from "bun:test";
import type { PTBlock } from "./cms";
import { toHTML } from "./portabletext";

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
