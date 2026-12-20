// Site-wide fields (globals) for themes and text blocks. Every globals edit
// publishes the "site" cache tag, which every rendered page already carries,
// so no globals tag is needed here.
import { globalValues, type PTBlock } from "./cms";
import { memoizeMenus } from "./menus";
import { isStaticOutput } from "./mode";

export type GlobalLink = { label: string; href: string };
// Values by key, in one language. A key is absent when the field has no value
// in that language or the default one, when it is not public, or when it was
// deleted.
export type Globals = Record<string, unknown>;

// A static build renders every page in one process; fetch each language once.
// The server renderer must not memoize, or edits would never show up.
const memoized = memoizeMenus((_: string, lang: string) => globalValues(lang));
export const loadGlobals = isStaticOutput ? (lang: string) => memoized("globals", lang) : globalValues;

const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === "object" && value !== null && !Array.isArray(value);
const isLink = (value: unknown): value is GlobalLink => isRecord(value) && typeof value.label === "string" && typeof value.href === "string";

export function globalText(globals: Globals, key: string): string {
  const value = globals[key];
  return typeof value === "string" ? value : "";
}

export function globalLinks(globals: Globals, key: string): GlobalLink[] {
  const value = globals[key];
  return Array.isArray(value) ? value.filter(isLink) : [];
}

type MarkDef = NonNullable<PTBlock["markDefs"]>[number];

// The key of the global a mark definition inserts, or undefined for any other mark.
function globalKey(def: MarkDef): string | undefined {
  return def._type === "global" && typeof def.key === "string" ? def.key : undefined;
}

const insertsGlobal = (block: PTBlock) => block._type === "block" && (block.markDefs ?? []).some((def) => globalKey(def) !== undefined);

// Whether any text block, at any depth (sections hold blocks too), inserts a global.
export function usesGlobals(value: unknown): boolean {
  if (Array.isArray(value)) return value.some(usesGlobals);
  if (!isRecord(value)) return false;
  if (value._type === "block" && Array.isArray(value.markDefs) && value.markDefs.some((def) => isRecord(def) && def._type === "global")) return true;
  return Object.values(value).some(usesGlobals);
}

// The text an inserted global shows in a sentence: a string as it is, a link
// by its label, a list of links by their labels. An image or a missing value
// shows nothing.
function inlineText(value: unknown): string {
  if (typeof value === "string") return value;
  if (isLink(value)) return value.label;
  if (Array.isArray(value)) return value.filter(isLink).map((link) => link.label).join(", ");
  return "";
}

function resolveTextBlock(block: PTBlock, globals: Globals): PTBlock {
  const defs = block.markDefs ?? [];
  const keyOfMark = new Map<string, string>();
  for (const def of defs) {
    const key = globalKey(def);
    if (key !== undefined) keyOfMark.set(def._key, key);
  }
  const markDefs = defs.map((def) => {
    const key = globalKey(def);
    const target = key === undefined ? undefined : globals[key];
    return isLink(target) ? { _key: def._key, _type: "link", href: target.href } : def;
  });
  const children = (block.children ?? []).flatMap((span) => {
    const key = (span.marks ?? []).map((mark) => keyOfMark.get(mark)).find((k) => k !== undefined);
    if (key === undefined) return [span];
    const text = inlineText(globals[key]);
    return text ? [{ ...span, text }] : [];
  });
  return { ...block, markDefs, children };
}

function resolveValue(value: unknown, globals: Globals): unknown {
  if (Array.isArray(value)) return value.map((item) => resolveValue(item, globals));
  if (!isRecord(value)) return value;
  if (typeof value._type === "string") return resolveBlock({ ...value, _type: value._type }, globals);
  return Object.fromEntries(Object.entries(value).map(([field, item]) => [field, resolveValue(item, globals)]));
}

function resolveBlock(block: PTBlock, globals: Globals): PTBlock {
  if (insertsGlobal(block)) return resolveTextBlock(block, globals);
  const fields: Record<string, unknown> = {};
  for (const [field, item] of Object.entries(block)) {
    if (typeof item === "object" && item !== null) fields[field] = resolveValue(item, globals);
  }
  return { ...block, ...fields };
}

// Puts the current value of each inserted global into the span that marks it,
// in text blocks at any depth. A link global becomes a link to its address. A
// global that is missing (not public, no value, deleted) drops its span,
// so the page shows nothing in its place.
export function resolveGlobals(blocks: PTBlock[], globals: Globals): PTBlock[] {
  return blocks.map((block) => resolveBlock(block, globals));
}

// The entry with its inserted globals filled in, in the entry's language. An
// entry that inserts none is returned as it is, without a fetch.
export async function withGlobals<E extends { lang: string; body: PTBlock[] }>(entry: E): Promise<E> {
  if (!usesGlobals(entry.body)) return entry;
  return { ...entry, body: resolveGlobals(entry.body, await loadGlobals(entry.lang)) };
}
