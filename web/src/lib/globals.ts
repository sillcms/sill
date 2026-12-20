// Site-wide fields (globals) for themes and text blocks. Every globals edit
// publishes the "site" cache tag, which every rendered page already carries,
// so no globals tag is needed here.
import { globalValues, type PTBlock } from "./cms";
import { isStaticOutput } from "./mode";

export type GlobalLink = { label: string; href: string };
// Values by key, in one language. A key is absent when the field has no value
// in that language or the default one, when it is not public, or when it was
// deleted.
export type Globals = Record<string, unknown>;

type GlobalsCache = Map<string, Promise<Globals>>;
// Where a request keeps the globals it fetched, so the route and its layout
// share one fetch per language.
export type GlobalsLocals = { globals?: GlobalsCache };

// A static build renders every page in one process, so it fetches each
// language once for the whole build. The server renderer keeps the values for
// one request only (in Astro.locals), or an edit would never show up.
export function globalsLoader(fetchValues: (lang: string) => Promise<Globals>, wholeBuild: boolean) {
  const build: GlobalsCache = new Map();
  return (lang: string, locals?: GlobalsLocals): Promise<Globals> => {
    const cache = wholeBuild ? build : locals ? (locals.globals ??= new Map()) : undefined;
    if (!cache) return fetchValues(lang);
    let pending = cache.get(lang);
    if (!pending) {
      pending = fetchValues(lang);
      cache.set(lang, pending);
    }
    return pending;
  };
}

export const loadGlobals = globalsLoader(globalValues, isStaticOutput);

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

// An inserted global: an inline object in a text block that names the global
// by key (admin/src/pt/convert.ts). The body never holds its value.
const isGlobalRef = (value: unknown): value is { _type: "global"; _key?: string; key: string } =>
  isRecord(value) && value._type === "global" && typeof value.key === "string";

// Whether any text block, at any depth (sections hold blocks too), inserts a global.
export function usesGlobals(value: unknown): boolean {
  if (isGlobalRef(value)) return true;
  if (Array.isArray(value)) return value.some(usesGlobals);
  return isRecord(value) && Object.values(value).some(usesGlobals);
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
  const markDefs: MarkDef[] = [...(block.markDefs ?? [])];
  const children = (block.children ?? []).flatMap((child, index) => {
    if (!isGlobalRef(child)) return [child];
    const value = globals[child.key];
    const text = inlineText(value);
    if (!text) return [];
    if (!isLink(value)) return [{ _type: "span" as const, text, marks: [] }];
    const linkKey = `${child._key ?? `global-${index}`}-link`;
    markDefs.push({ _type: "link", _key: linkKey, href: value.href });
    return [{ _type: "span" as const, text, marks: [linkKey] }];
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
  if (block._type === "block" && (block.children ?? []).some(isGlobalRef)) return resolveTextBlock(block, globals);
  const fields: Record<string, unknown> = {};
  for (const [field, item] of Object.entries(block)) {
    if (typeof item === "object" && item !== null) fields[field] = resolveValue(item, globals);
  }
  return { ...block, ...fields };
}

// Replaces each inserted global with its current value, in text blocks at any
// depth. A link global becomes a link to its address. A global that is
// missing (not public, no value, deleted) leaves nothing in its place.
export function resolveGlobals(blocks: PTBlock[], globals: Globals): PTBlock[] {
  return blocks.map((block) => resolveBlock(block, globals));
}

// The entry with its inserted globals filled in, in the entry's language. An
// entry that inserts none is returned as it is, without a fetch. Pass the
// request's locals so the layout reuses the same fetch.
export async function withGlobals<E extends { lang: string; body: PTBlock[] }>(entry: E, locals?: GlobalsLocals): Promise<E> {
  if (!usesGlobals(entry.body)) return entry;
  return { ...entry, body: resolveGlobals(entry.body, await loadGlobals(entry.lang, locals)) };
}
