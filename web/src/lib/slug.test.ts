import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { canonicalSlug, encodeSlug } from "./slug";

type Cases = {
  canonical: ({ name: string; input: string; valid: true; canonical: string; encoded: string; decomposed?: boolean } | { name: string; input: string; valid: false; decomposed?: boolean })[];
  latin: { letter: string; ascii: string }[];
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
