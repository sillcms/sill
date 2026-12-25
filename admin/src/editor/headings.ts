import { type Json, blockText, objects, settingsOf, str } from './sections';

// Where the text of a section's heading is edited: a field of the section's
// card, and for a heading inside a column which one of its headings it is.
export type SectionTarget = { key: string; field: string; nth?: number };
export type Heading = { level: number; text: string; section?: SectionTarget };

export const oneLine = (text: string) => text.replace(/\s+/g, ' ').trim();

export function headingLevel(style: unknown): number {
  const match = typeof style === 'string' ? /^h([1-6])$/.exec(style) : null;
  return match?.[1] ? Number(match[1]) : 0;
}

function textHeadings(blocks: Json[]): Heading[] {
  return blocks.flatMap((b) => {
    const level = b._type === 'block' && !b.listItem ? headingLevel(b.style) : 0;
    return level > 0 ? [{ level, text: oneLine(blockText(b)) }] : [];
  });
}

// The headings a page section shows on the site, at the levels Section.astro
// in web/ gives them. A hidden section shows none.
export function sectionHeadings(section: Json): Heading[] {
  if (settingsOf(section).hidden === true) return [];
  const at = (field: string, nth?: number): { section: SectionTarget } => ({
    section: { key: str(section._key), field, ...(nth !== undefined && { nth }) },
  });
  if (section._type === 'sectionQuote') return [];
  if (section._type === 'sectionColumns') {
    return objects(section.columns).flatMap((column, i) =>
      textHeadings(objects(column.blocks)).map((h, nth) => ({ ...h, ...at(`columns.${i}`, nth) })),
    );
  }
  const text = oneLine(str(section.heading));
  const own: Heading[] = text ? [{ level: 2, text, ...at('heading') }] : [];
  if (section._type !== 'sectionCards') return own;
  const cards = objects(section.cards).map((card, i) => ({ level: text ? 3 : 2, text: oneLine(str(card.title)), ...at(`cards.${i}.title`) }));
  return [...own, ...cards.filter((card) => card.text !== '')];
}

// Every heading of a stored body in page order.
export function bodyHeadings(body: readonly Json[]): Heading[] {
  return body.flatMap((b) => (b._type === 'block' ? textHeadings([b]) : sectionHeadings(b)));
}
