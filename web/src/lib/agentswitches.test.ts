import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { markdownCopiesHeader } from "./agentswitches";

// The Go front door strips this header before a visitor sees it; a rename on
// one side only would leak it, so both sides must agree.
test("the renderer sends the header name the front door strips", () => {
  const source = readFileSync(join(import.meta.dir, "..", "..", "..", "api", "internal", "sitecache", "markdown.go"), "utf8");
  const goName = source.match(/const markdownCopiesHeader = "([^"]+)"/)?.[1];
  expect(goName).toBe(markdownCopiesHeader);
});
