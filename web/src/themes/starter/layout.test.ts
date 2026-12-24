import { readFileSync } from "node:fs";
import { expect, test } from "bun:test";

test("starter post cards fit a 320-pixel-wide page instead of sizing it to their longest word", () => {
  const css = readFileSync(new URL("./layout.css", import.meta.url), "utf8");
  expect(css).toMatch(/\.post-list\s*\{[^}]*grid-template-columns:\s*minmax\(0, 1fr\)/s);
  expect(css).toMatch(/\.post-card\s*\{[^}]*overflow-wrap:\s*anywhere/s);
});
