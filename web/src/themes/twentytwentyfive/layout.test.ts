import { readFileSync } from "node:fs";
import { expect, test } from "bun:test";

const read = (name: string) => readFileSync(new URL(name, import.meta.url), "utf8");
const css = ["./layout.css", "./singular.css", "./archive.css", "./not-found.css", "./sections.css"].map(read).join("\n");

test("Twenty Twenty-Five's text and text-coupled spacing scale with the reader's font size", () => {
  expect(css).not.toMatch(/letter-spacing:\s*-?[0-9.]+px/);
  expect(css).not.toMatch(/--tt5-(?:space|content|wide-size)[^:]*:\s*[^;]*px/);
  expect(css).not.toMatch(/@media\s*\((?:min|max)-width:\s*[0-9.]+px\)/);
  expect(css).not.toMatch(/\.tt5-tags a\s*\{[^}]*white-space:\s*nowrap/s);
  expect(css).toMatch(/\.tt5-menu-button\s*\{[^}]*^\s*min-block-size:/ms);
  expect(css).not.toMatch(/\.tt5-menu-button\s*\{[^}]*^\s*block-size:/ms);
  expect(read("./Layout.astro")).toContain('<meta name="text-scale" content="scale" />');
});
