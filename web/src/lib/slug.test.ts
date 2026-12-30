import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { canonicalSlug, encodeSlug } from "./slug";

type Cases = {
  canonical: ({ name: string; input: string; valid: true; canonical: string; encoded: string; decomposed?: boolean } | { name: string; input: string; valid: false; decomposed?: boolean })[];
  latin: { letter: string; ascii: string }[];
  ignorable: { from: string; to: string }[];
};

// The server and admin tests read this same table, so the three slug rules
// cannot drift apart.
const cases: Cases = JSON.parse(readFileSync(new URL("../../../shared/slug-cases.json", import.meta.url), "utf8"));

test("canonicalSlug matches the shared table", () => {
  for (const tc of cases.canonical) {
    const input = tc.decomposed ? "café-über" : tc.input;
    const got = canonicalSlug(input);
    if (tc.valid) {
      expect(got, tc.name).toBe(tc.canonical);
      expect(encodeSlug(got ?? ""), `${tc.name} encoded`).toBe(tc.encoded);
    } else {
      expect(got, tc.name).toBeNull();
    }
  }
});

test("canonicalSlug refuses the shared invisible characters", () => {
  const accepted: string[] = [];
  for (const { from, to } of cases.ignorable) {
    for (let code = parseInt(from, 16); code <= parseInt(to, 16); code++) {
      const rune = String.fromCodePoint(code);
      if ([rune, `a${rune}b`, `ab${rune}`].some((input) => canonicalSlug(input) !== null)) accepted.push(code.toString(16));
    }
  }
  expect(accepted).toEqual([]);
});
