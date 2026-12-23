// Sample sections the admin's section picker shows, each drawn by the active
// theme (#785). The text is fixed here; only a _draft sample carries a section
// of the entry being edited, under the live preview token's privacy rules.
import type { PTBlock } from "./cms";
import { isKnownSection, isObj, isSection, type SectionStyles, type SectionType } from "./sections";

/** The anchor every sample gets, so the picker's frame can scroll to it. */
export const SAMPLE_ANCHOR = "sill-sample";
/** The style segment of a sample's address for the default look. */
export const DEFAULT_SAMPLE_STYLE = "_default";

/**
 * The type segment that draws a section of the draft itself, named by its key
 * in the style segment. No section type can start with an underscore.
 */
export const DRAFT_SAMPLE_TYPE = "_draft";

/**
 * The draft's section with this key as a sample, or null when the body has
 * none. One hidden on the site is drawn too: its card shows it in the editor.
 */
export function draftSample(body: PTBlock[], key: string): PTBlock | null {
  const block = body.find((candidate) => isSection(candidate) && candidate._key === key);
  return block ? { ...block, settings: { ...(isObj(block.settings) ? block.settings : {}), anchorId: SAMPLE_ANCHOR } } : null;
}

function textBlock(key: string, text: string): PTBlock {
  return { _type: "block", _key: key, style: "normal", markDefs: [], children: [{ _type: "span", text, marks: [] }] };
}

const samples: Record<SectionType, () => Record<string, unknown>> = {
  sectionHero: () => ({
    heading: "A clear headline",
    subheading: "One sentence on what you offer and who it is for.",
    buttons: [{ text: "Get started", href: "/" }, { text: "Learn more", href: "/" }],
  }),
  sectionColumns: () => ({
    columns: [
      { blocks: [textBlock("c1", "The first column holds text, images and other blocks.")] },
      { blocks: [textBlock("c2", "The second column sits beside it on wide screens.")] },
    ],
  }),
  sectionCards: () => ({
    heading: "What we do",
    cards: [
      { title: "First card", text: "A line about the first thing." },
      { title: "Second card", text: "A line about the second thing." },
      { title: "Third card", text: "A line about the third thing." },
    ],
  }),
  sectionCta: () => ({ heading: "Ready to start?", text: "Tell us what you need.", button: { text: "Contact us", href: "/" } }),
  sectionFaq: () => ({
    heading: "Questions",
    items: [
      { question: "A question people ask?", answer: [textBlock("a1", "The answer.")] },
      { question: "Another question?", answer: [textBlock("a2", "Another answer.")] },
    ],
  }),
  sectionQuote: () => ({ quote: "A short quote from someone you worked with.", name: "A. Person", role: "Role, Company" }),
  sectionLogos: () => ({ heading: "Trusted by", logos: [] }),
  sectionInstall: () => ({ heading: "Install", intro: "One command to start.", commands: [{ label: "Shell", command: "npm install example" }] }),
  sectionComparison: () => ({
    heading: "How we compare",
    columns: [{ heading: "Us", highlighted: true }, { heading: "Them" }],
    rows: [
      { label: "A feature", cells: [{ value: "yes" }, { value: "no" }] },
      { label: "Another feature", cells: [{ value: "yes" }, { value: "yes" }] },
    ],
  }),
};

/**
 * The sample for a section type in one of the theme's styles, or null when the
 * type is unknown or the theme declares no such style for it.
 */
export function sampleSection(type: string, style: string, styles: SectionStyles | undefined): PTBlock | null {
  if (!isKnownSection(type)) return null;
  const settings: Record<string, unknown> = { anchorId: SAMPLE_ANCHOR };
  if (style !== DEFAULT_SAMPLE_STYLE) {
    if (!styles?.[type]?.some((s) => s.key === style)) return null;
    settings.style = style;
  }
  return { _type: type, _key: "sample", ...samples[type](), settings };
}
