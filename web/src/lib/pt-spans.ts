import type { PTBlock, PTSpan } from "./cms";

// A text block's spans. An inserted global the page did not resolve
// (lib/globals.ts) is left out, so it shows nothing.
export const textSpans = (block: PTBlock): PTSpan[] => (block.children ?? []).filter((child): child is PTSpan => child._type === "span");
