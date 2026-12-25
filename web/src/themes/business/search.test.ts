import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";

const read = (path: string) => {
  try {
    return readFileSync(new URL(path, import.meta.url), "utf8");
  } catch {
    return "";
  }
};

// The markup is shared and brings no look for its results, so a class it gains needs a rule here.
test("business theme styles every class of the shared search results, live and static", () => {
  const markup = read("../../components/SearchResults.astro");
  const classes = [...new Set([...markup.matchAll(/(?:class|Class)="((?:post-|muted|eyebrow|page-heading)[\w-]*)"/g)].map((match) => match[1] ?? ""))];
  const css = read("./search.css");
  expect(classes.length).toBeGreaterThan(5);
  expect(classes.filter((name) => !new RegExp(`\\.${name}(?![\\w-])`).test(css))).toEqual([]);
  expect(read("./search.astro")).toContain('import "./search.css";');
});
