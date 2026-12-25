import { expect, test } from "bun:test";
import type { PTBlock } from "./cms";
import { portableTextMarkdown } from "./markdown";
import { toHTML } from "./portabletext";
import { markDefinitions, textSpans } from "./pt-spans";
import { plainText } from "./sections";
import { expectSimilarWork } from "../test-utils";

// A body stored before globals existed: its text children carry no _type.
const storedBlock: PTBlock = JSON.parse(
  '{"_type":"block","children":[{"text":"Existing content"},{"_type":"span","text":" typed"},{"_type":"global","key":"phone"}]}',
);
const storedBody = [storedBlock];

test("keeps typed and untyped spans and drops an unresolved global", () => {
  expect(textSpans(storedBlock).map((span) => span.text)).toEqual(["Existing content", " typed"]);
});

test("renderers show untyped spans from a stored body", () => {
  expect(toHTML(storedBody)).toContain("Existing content typed");
  expect(portableTextMarkdown(storedBody)).toContain("Existing content typed");
  expect(plainText(storedBody)).toBe("Existing content typed");
});

const linked = (marks: string[], keys: string[]): PTBlock => ({
  _type: "block",
  markDefs: keys.map((key, index) => ({ _key: key, _type: "link", href: `/${index}` })),
  children: marks.map((mark) => ({ _type: "span", text: "a", marks: [mark] })),
});

test("the first of two definitions with one key counts", () => {
  const block = linked(["k"], ["k", "k"]);
  expect(markDefinitions(block).get("k")?.href).toBe("/0");
  expect(toHTML([block])).toBe('<p><a href="/0">a</a></p>');
  expect(portableTextMarkdown([block])).toBe("[a](/0)\n");
});

test.each([["HTML", toHTML], ["Markdown", portableTextMarkdown]] as const)("%s takes as long for a mark whose definition is the last as for the first", (_name, render) => {
  const keys = Array.from({ length: 8_000 }, (_, index) => `k${index}`);
  const block = (mark: string) => linked(keys.map(() => mark), keys);
  expectSimilarWork((body: PTBlock) => render([body]), block("k7999"), block("k0"));
});
