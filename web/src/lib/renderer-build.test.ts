import { afterEach, beforeEach, expect, test } from "bun:test";
import { cpSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { rendererBuild, sourceHash } from "./renderer-build";

let root: string;
beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), "renderer-build-"));
  mkdirSync(join(root, "one/src/themes"), { recursive: true });
  writeFileSync(join(root, "one/package.json"), "{}");
  writeFileSync(join(root, "one/bun.lock"), "{}");
  writeFileSync(join(root, "one/astro.config.mjs"), "export default {};");
  writeFileSync(join(root, "one/src/page.astro"), "<p>page</p>");
  writeFileSync(join(root, "one/src/themes/theme.css"), "p { color: red }");
});
afterEach(() => rmSync(root, { recursive: true }));

test("two checkouts of the same files are one build", () => {
  cpSync(join(root, "one"), join(root, "another"), { recursive: true });
  expect(sourceHash(join(root, "another"))).toBe(sourceHash(join(root, "one")));
});

test("a changed file, dependency or build setting is a new build", () => {
  const first = sourceHash(join(root, "one"), ["https://example.test/"]);
  expect(sourceHash(join(root, "one"), ["https://moved.example/"])).not.toBe(first);
  writeFileSync(join(root, "one/src/themes/theme.css"), "p { color: blue }");
  const styled = sourceHash(join(root, "one"), ["https://example.test/"]);
  expect(styled).not.toBe(first);
  writeFileSync(join(root, "one/bun.lock"), '{"astro":"8"}');
  const updated = sourceHash(join(root, "one"), ["https://example.test/"]);
  expect(updated).not.toBe(styled);
  writeFileSync(join(root, "one/astro.config.mjs"), 'export default { build: { assets: "files" } };');
  expect(sourceHash(join(root, "one"), ["https://example.test/"])).not.toBe(updated);
});

test("the header follows the variables pages read at run time and no others", () => {
  const env = { SITE_THEME: "starter", SITE_NAME: "Notes", PORT: "4321" };
  const first = rendererBuild("build", env);
  expect(rendererBuild("build", { PORT: "4400", SITE_NAME: "Notes", SITE_THEME: "starter" })).toBe(first);
  expect(rendererBuild("build", { ...env, SITE_THEME: "business" })).not.toBe(first);
  expect(rendererBuild("build", { ...env, NOT_FOUND_BEACON_URL: "https://example.test/beacon" })).not.toBe(first);
  expect(rendererBuild("rebuilt", env)).not.toBe(first);
});
