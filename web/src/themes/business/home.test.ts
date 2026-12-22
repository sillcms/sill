import { expect, test } from "bun:test";
import type { SiteSettings } from "../../lib/cms";
import { homeSections, isHomeEntry } from "./home";

test("isHomeEntry follows the configured home and the page/home fallback", () => {
  const settings: SiteSettings = {
    languages: {
      en: { home: { type: "page", slug: "start" } },
      de: {},
    },
  };
  expect(isHomeEntry({ type: "page", slug: "start", lang: "en" }, settings)).toBe(true);
  expect(isHomeEntry({ type: "page", slug: "home", lang: "en" }, settings)).toBe(false);
  expect(isHomeEntry({ type: "page", slug: "home", lang: "de" }, settings)).toBe(true);
  expect(isHomeEntry({ type: "post", slug: "home", lang: "de" }, settings)).toBe(false);
});

test("homeSections starts a new section at each h2 after the first content", () => {
  const text = (value: string) => ({ _type: "block", children: [{ _type: "span" as const, text: value }] });
  const heading = (value: string) => ({ ...text(value), style: "h2" });
  const sections = homeSections([text("intro"), heading("one"), text("first"), heading("two"), text("second")]);
  expect(sections.map((section) => section.length)).toEqual([1, 2, 2]);
  expect(sections[1]?.[0]?.style).toBe("h2");
  expect(homeSections([heading("one"), text("first")]).map((section) => section.length)).toEqual([2]);
});

test("homeSections puts each page section in a part of its own", () => {
  const text = (value: string) => ({ _type: "block", children: [{ _type: "span" as const, text: value }] });
  const hero = { _type: "sectionHero", heading: "Hi" };
  const quote = { _type: "sectionQuote", quote: "Q" };
  expect(homeSections([text("a"), hero, quote, text("b")])).toEqual([[text("a")], [hero], [quote], [text("b")]]);
});

test("homeSections leaves unknown sections out and still reports them", () => {
  const hero = { _type: "sectionHero", heading: "Hi" };
  const quote = { _type: "sectionQuote", quote: "Q" };
  const future = { _type: "sectionFuture", heading: "Later" };
  const later = { _type: "sectionLater", heading: "Later" };
  const reported: string[] = [];
  expect(homeSections([hero, future, later, quote], (type) => reported.push(type))).toEqual([[hero], [quote]]);
  expect(reported).toEqual(["sectionFuture", "sectionLater"]);
});

test("homeSections leaves hidden and empty sections out without splitting text", () => {
  const text = (value: string) => ({ _type: "block", children: [{ _type: "span" as const, text: value }] });
  const first = text("a");
  const last = text("b");
  const hidden = { _type: "sectionCta", heading: "Later", settings: { hidden: true } };
  const empty = { _type: "sectionComparison", heading: "Compare", columns: [{ heading: "Sill" }], rows: [] };
  expect(homeSections([first, hidden, empty, last])).toEqual([[first, last]]);
});
