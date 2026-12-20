import { expect, test } from "bun:test";
import type { PTBlock } from "./cms";
import { portableTextMarkdown } from "./markdown";
import { toHTML } from "./portabletext";
import { textSpans } from "./pt-spans";
import { plainText } from "./sections";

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
