// Page sections (#682) as the public site reads them. Every value comes from
// the stored body, so each reader checks the shape again: a section the API
// let through under a later schema must not break the page.
import type { PTBlock } from "./cms";
import { textSpans } from "./pt-spans";
import { safeHref } from "./portabletext";

export const sectionTypes = ["sectionHero", "sectionColumns", "sectionCards", "sectionCta", "sectionFaq", "sectionQuote", "sectionLogos", "sectionInstall", "sectionComparison"] as const;
export type SectionType = (typeof sectionTypes)[number];

export type Obj = Record<string, unknown>;
export type SectionButton = { text: string; href: string; index: number };

// Settings map to class names from these lists only, never to CSS values.
const backgrounds = ["default", "muted", "accent", "dark"];
const spacings = ["none", "small", "medium", "large"];
const widths = ["narrow", "normal", "wide", "full"];
const alignments = ["left", "center", "right"];
const anchorPattern = /^[A-Za-z][A-Za-z0-9_-]{0,63}$/;
// Ids the shipped layouts own outside page sections.
const siteElementIds = new Set(["content", "language-menu", "language-menu-trigger", "footer-language-menu", "footer-language-menu-trigger", "tt5-search-input"]);

/** Reports whether block is a page section, known to this site or not. */
export function isSection(block: PTBlock): boolean {
  return typeof block._type === "string" && block._type.startsWith("section");
}

export function isKnownSection(type: string): type is SectionType {
  return sectionTypes.some((known) => known === type);
}

function settingsOf(block: PTBlock): Obj {
  return isObj(block.settings) ? block.settings : {};
}

export function sectionHidden(block: PTBlock): boolean {
  return isSection(block) && settingsOf(block).hidden === true;
}

/** Whether a known section draws any of its own content, before a theme's style runs. */
export function sectionEmpty(block: PTBlock): boolean {
  const heading = text(block.heading).trim();
  switch (block._type) {
    case "sectionHero":
    case "sectionCta":
      return !heading;
    case "sectionQuote":
      return !text(block.quote).trim();
    case "sectionInstall":
      return installCommands(block).length === 0;
    case "sectionComparison":
      return !heading || comparisonTable(block).rows.length === 0;
    default:
      return false;
  }
}

/** blocks without the sections marked hidden on the site. */
export function visibleBlocks(blocks: PTBlock[]): PTBlock[] {
  return blocks.filter((block) => !sectionHidden(block));
}

function choice(value: unknown, allowed: string[], fallback: string): string {
  return typeof value === "string" && allowed.includes(value) ? value : fallback;
}

export function sectionClasses(block: PTBlock): string[] {
  const settings = settingsOf(block);
  const kind = block._type.slice("section".length).toLowerCase();
  const classes = [
    "cms-section",
    `cms-section-${kind}`,
    `cms-section-bg-${choice(settings.background, backgrounds, "default")}`,
    `cms-section-space-${choice(settings.spacing, spacings, "medium")}`,
    `cms-section-width-${choice(settings.width, widths, "normal")}`,
  ];
  if (block._type === "sectionHero") classes.push(`cms-hero-align-${choice(block.alignment, alignments, "left")}`);
  if (block._type === "sectionCta" && block.style === "accent") classes.push("cms-cta-accent");
  if (block._type === "sectionColumns") classes.push(`cms-columns-${objects(block.columns).length === 3 ? 3 : 2}`);
  return classes;
}

export type SectionStyleProps = { block: PTBlock; id: string; headingId: string; styleKey: string };

/**
 * One look a theme offers for a section type. The editor picks it by key in
 * the admin; `component`, when set, draws the inside of the section instead
 * of Sill's default rendering, and the section gets `cms-section-style-<key>`
 * either way.
 */
export type SectionStyle = {
  key: string;
  label: string;
  description: string;
  component?: (props: SectionStyleProps) => unknown;
};

export type SectionStyles = Partial<Record<SectionType, readonly SectionStyle[]>>;

/**
 * The style the section asks for when the theme declares it for the
 * section's type, else undefined: a style the theme no longer offers, or
 * none, gets the default look.
 */
export function sectionStyle(block: PTBlock, styles: SectionStyles | undefined): SectionStyle | undefined {
  const key = settingsOf(block).style;
  if (typeof key !== "string" || !isKnownSection(block._type)) return undefined;
  return styles?.[block._type]?.find((style) => style.key === key);
}

export function sectionStylesJson(styles: SectionStyles | undefined): Record<string, { key: string; label: string; description: string }[]> {
  const out: Record<string, { key: string; label: string; description: string }[]> = {};
  for (const type of sectionTypes) {
    const list = styles?.[type] ?? [];
    if (list.length) out[type] = list.map(({ key, label, description }) => ({ key, label, description }));
  }
  return out;
}

export function sectionLabel(block: PTBlock): string {
  return text(block.label).replace(/\s+/g, " ").trim();
}

// Spaces are Unicode White_Space, as the API and the editor count them;
// JavaScript's \s and trim() miss U+0085.
function shortText(value: unknown): string {
  return text(value).replace(/\p{White_Space}+/gu, " ").replace(/^ | $/g, "");
}

/** The short word on a card or an FAQ item, such as "New", or "". */
export function badgeOf(item: { badge?: unknown }): string {
  return shortText(item.badge);
}

/** The words of a card's own link, or "" when its title is the link or it has none. */
export function cardLinkLabel(card: Obj): string {
  return href(card.href) ? shortText(card.linkLabel) : "";
}

/** The section's id: its anchor id when valid, else one made from its key or position. */
export function sectionId(block: PTBlock, fallback: string): { id: string; anchored: boolean } {
  const anchor = settingsOf(block).anchorId;
  if (typeof anchor === "string" && anchorPattern.test(anchor) && !siteElementIds.has(anchor)) return { id: anchor, anchored: true };
  const key = typeof block._key === "string" ? block._key.replace(/[^A-Za-z0-9_-]/g, "").slice(0, 40) : "";
  return { id: `section-${key || fallback}`, anchored: false };
}

/**
 * Whether the section's id comes from its anchor or key alone. One with
 * neither gets an id from its place in the body, which a theme that splits the
 * body can number differently from a section drawn on its own.
 */
export function sectionIdIsStable(block: PTBlock): boolean {
  const named = sectionId(block, "");
  return named.anchored || named.id !== "section-";
}

// Anchors are document-global while sections are edited one at a time. A
// stored duplicate keeps the first target; the rest fall back to no anchor.
export function uniqueSectionAnchors(blocks: PTBlock[], taken = new Set(siteElementIds)): PTBlock[] {
  let changed = false;
  const out = blocks.map((block) => {
    if (!isKnownSection(block._type) || sectionHidden(block) || sectionEmpty(block)) return block;
    const settings = settingsOf(block);
    const anchor = settings.anchorId;
    if (typeof anchor !== "string" || !anchorPattern.test(anchor)) return block;
    if (!taken.has(anchor)) {
      taken.add(anchor);
      return block;
    }
    const clean = { ...settings };
    delete clean.anchorId;
    changed = true;
    return { ...block, settings: clean };
  });
  return changed ? out : blocks;
}

/** The bodies of entries drawn together in one document, without a section key or anchor two of them share. */
export function bodiesInOneDocument(bodies: PTBlock[][]): PTBlock[][] {
  const taken = new Set(siteElementIds);
  return bodies.map((body, entry) =>
    uniqueSectionAnchors(body, taken).map((block, index) => (isSection(block) ? { ...block, _key: `${entry + 1}-${text(block._key) || index + 1}` } : block)),
  );
}

export function isObj(value: unknown): value is Obj {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

export function objects(value: unknown): Obj[] {
  return Array.isArray(value) ? value.filter(isObj) : [];
}

export function indexedObjects(value: unknown): { item: Obj; index: number }[] {
  return Array.isArray(value) ? value.flatMap((item, index) => (isObj(item) ? [{ item, index }] : [])) : [];
}

/** value as text blocks, for an FAQ answer or a column. */
export function blocksOf(value: unknown): PTBlock[] {
  return objects(value).filter((block): block is PTBlock => typeof block._type === "string");
}

/** A button or link target the site may follow, or "" for one it refuses. */
export function href(value: unknown): string {
  const target = text(value);
  const safe = safeHref(target);
  return target && safe !== "#" ? safe : "";
}

export function buttons(block: PTBlock): SectionButton[] {
  const list = block._type === "sectionCta" ? [block.button] : Array.isArray(block.buttons) ? block.buttons : [];
  return indexedObjects(list).flatMap(({ item: button, index }) => {
    const label = text(button.text).trim();
    const target = href(button.href);
    return label && target ? [{ text: label, href: target, index }] : [];
  });
}

/** The blocks a column shows: text, lists and images, never imported HTML or a nested section. */
export function columnBlocks(column: Obj): PTBlock[] {
  return blocksOf(column.blocks).filter((block) => block._type !== "importedHtml" && !isSection(block));
}

/** The plain text of text blocks, one paragraph per block. */
export function plainText(blocks: PTBlock[]): string {
  return blocks
    .filter((block) => block._type === "block")
    .map((block) => textSpans(block).map((span) => span.text ?? "").join(""))
    .filter((paragraph) => paragraph.trim() !== "")
    .join("\n\n");
}

export type InstallCommand = { label: string; command: string };

export function installCommands(block: PTBlock): InstallCommand[] {
  return objects(block.commands).flatMap((item) => {
    const command = text(item.command);
    // trim() only spots a blank command: the stored value is copied as is, so
    // a leading space (shell history) or a trailing one survives.
    return command.trim() && !/[\r\n]/.test(command) ? [{ label: text(item.label).trim(), command }] : [];
  });
}

// index is the item's place in the stored list, counted before empty items are
// dropped, so the live preview can name the field it shows.
export type FaqItem = { question: string; badge: string; answer: PTBlock[]; index: number };

export function faqItems(block: PTBlock): FaqItem[] {
  return indexedObjects(block.items).flatMap(({ item, index }) => {
    const question = text(item.question).trim();
    const answer = blocksOf(item.answer).filter((b) => b._type === "block");
    return question && answer.length ? [{ question, badge: badgeOf(item), answer, index }] : [];
  });
}

/**
 * One FAQPage node for every question in the page's visible FAQ sections, or
 * null when it has none, so a page never carries two.
 */
export function faqPageJsonLd(blocks: PTBlock[], id: string) {
  const questions = visibleBlocks(blocks)
    .filter((block) => block._type === "sectionFaq")
    .flatMap(faqItems)
    .map(({ question, answer }) => ({
      "@type": "Question",
      name: question,
      acceptedAnswer: { "@type": "Answer", text: plainText(answer) },
    }))
    .filter((q) => q.acceptedAnswer.text !== "");
  return questions.length ? { "@type": "FAQPage", "@id": id, mainEntity: questions } : null;
}

export type ComparisonValue = "yes" | "no" | "partial" | "text";
export type ComparisonCell = { value: ComparisonValue; text: string };
export type ComparisonTable = {
  columns: { heading: string; highlighted: boolean; index: number }[];
  rows: { label: string; note: string; cells: ComparisonCell[]; index: number }[];
};

/** What yes, no and partial cells say, to screen readers and in the Markdown copy. */
export const comparisonWords: Record<Exclude<ComparisonValue, "text">, string> = { yes: "Yes", no: "No", partial: "Partial" };

function comparisonCell(value: unknown): ComparisonCell {
  const cell = isObj(value) ? value : {};
  const kind = cell.value;
  if (kind === "yes" || kind === "no" || kind === "partial") return { value: kind, text: "" };
  return { value: "text", text: text(cell.text).trim() };
}

/**
 * The columns and rows of a comparison section, each row holding exactly one
 * cell per column. A row without a label is left out; no rows means the
 * section shows nothing.
 */
export function comparisonTable(block: PTBlock): ComparisonTable {
  let highlighted = false;
  const columns = indexedObjects(block.columns).map(({ item: column, index }) => {
    const on = column.highlighted === true && !highlighted;
    highlighted ||= on;
    return { heading: text(column.heading).trim(), highlighted: on, index };
  });
  const rows = indexedObjects(block.rows).flatMap(({ item: row, index }) => {
    const label = text(row.label).trim();
    if (!label) return [];
    const cells = Array.isArray(row.cells) ? row.cells : [];
    return [{ label, note: text(row.note).trim(), cells: columns.map((_, i) => comparisonCell(cells[i])), index }];
  });
  return { columns, rows };
}
