import { expect, test } from "bun:test";
import { readFileSync, writeFileSync } from "node:fs";
import { themes } from "./index";
import { catalogJson, catalogPath } from "./catalog";

test("the theme list the API embeds is the one this folder declares", () => {
  if (process.env.UPDATE_THEMES === "1") writeFileSync(catalogPath, catalogJson());
  const embedded = readFileSync(catalogPath, "utf8");
  if (embedded !== catalogJson()) {
    throw new Error("api/internal/themes/themes.json is out of date. In web/, run: UPDATE_THEMES=1 bun test src/themes/catalog.test.ts, then build the API again.");
  }
});

test("a theme's folder, key and options are usable by the API", () => {
  for (const [folder, theme] of Object.entries(themes)) {
    expect(theme.meta.key).toBe(folder);
    const keys = (theme.options ?? []).map((option) => option.key);
    expect(new Set(keys).size).toBe(keys.length);
    for (const key of [folder, ...keys]) expect(key).toMatch(/^[a-z][a-z0-9_-]*$/);
  }
});
