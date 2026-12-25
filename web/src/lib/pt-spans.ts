import type { PTBlock, PTSpan } from "./cms";

// A text block's spans. An inserted global the page did not resolve
// (lib/globals.ts) is left out, so it shows nothing. A child stored without a
// _type is a span, as it was before globals existed.
export const textSpans = (block: PTBlock): PTSpan[] => (block.children ?? []).filter((child): child is PTSpan => child._type !== "global");

type MarkDef = NonNullable<PTBlock["markDefs"]>[number];

/** The definitions of a block's marks by key. The first of two with one key counts. */
export function markDefinitions(block: PTBlock): Map<string, MarkDef> {
  const byKey = new Map<string, MarkDef>();
  for (const def of block.markDefs ?? []) {
    if (!byKey.has(def._key)) byKey.set(def._key, def);
  }
  return byKey;
}
