import { expect, test } from "bun:test";
import { DEFAULT_SAMPLE_STYLE, SAMPLE_ANCHOR, sampleSection } from "./section-samples";
import { sectionStyle, sectionTypes, type SectionStyles } from "./sections";

const styles: SectionStyles = { sectionHero: [{ key: "split", label: "Split", description: "" }] };

test("every section type has a sample with the picker's anchor", () => {
  for (const type of sectionTypes) {
    const block = sampleSection(type, DEFAULT_SAMPLE_STYLE, undefined);
    expect(block?._type).toBe(type);
    expect(block?.settings).toEqual({ anchorId: SAMPLE_ANCHOR });
  }
});

test("a sample takes only a style the theme declares for its type", () => {
  const split = sampleSection("sectionHero", "split", styles);
  expect(split && sectionStyle(split, styles)?.key).toBe("split");
  expect(sampleSection("sectionCta", "split", styles)).toBeNull();
  expect(sampleSection("sectionHero", "nope", styles)).toBeNull();
  expect(sampleSection("sectionHero", "split", undefined)).toBeNull();
  expect(sampleSection("sectionNope", DEFAULT_SAMPLE_STYLE, styles)).toBeNull();
});
