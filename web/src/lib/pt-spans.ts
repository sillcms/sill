import type { PTBlock, PTSpan } from "./cms";

// A text block's spans. An inserted global the page did not resolve
// (lib/globals.ts) is left out, so it shows nothing. A child stored without a
// _type is a span, as it was before globals existed.
export const textSpans = (block: PTBlock): PTSpan[] => (block.children ?? []).filter((child): child is PTSpan => child._type !== "global");
