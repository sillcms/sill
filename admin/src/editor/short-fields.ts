import { knownField } from './liveEditProtocol';
import { isObject, type Json, objects, str } from './sections';

// The fields a click on the page edits in a popover (#795): a button's text
// and link, and an image's alternative text.
export type ShortField = { kind: 'button'; text: string; href: string } | { kind: 'image'; src: string; alt: string };
export type ShortFieldPatch = { text?: string; href?: string } | { alt?: string };

// A path to the object holding the field: "button", "photo", "logos.0", "cards.1.image".
const PATH = /^(?:(\w+)\.(\d+)(?:\.(image))?|(\w+))\.(text|alt)$/;
const BUTTON_AT = /^(buttons\.\d+|button)\.text$/;
const IMAGE_AT = /\.alt$/;

// The object a short field's path names, and the section with that object replaced.
function holder(block: Json, field: string): { value: Json; replace: (next: Json) => Json } | null {
  const [, listKey, at, inner, key] = PATH.exec(field) ?? [];
  if (key !== undefined) {
    const value = block[key];
    return isObject(value) ? { value, replace: (next) => ({ ...block, [key]: next }) } : null;
  }
  if (listKey === undefined) return null;
  const items = objects(block[listKey]);
  const item = items[Number(at)];
  const value = inner === undefined ? item : item?.[inner];
  if (!item || !isObject(value)) return null;
  return {
    value,
    replace: (next) => ({ ...block, [listKey]: items.map((it) => (it !== item ? it : inner === undefined ? next : { ...item, [inner]: next })) }),
  };
}

/** The short field a frame message names, or null when the section has no such field or it takes no popover. */
export function readShortField(block: Json, field: string): ShortField | null {
  if (!knownField(block._type, field)) return null;
  const value = holder(block, field)?.value;
  if (!value) return null;
  if (BUTTON_AT.test(field)) return { kind: 'button', text: str(value.text), href: str(value.href) };
  // The API refuses alternative text on an image marked decorative.
  if (IMAGE_AT.test(field) && value.decorative !== true) return { kind: 'image', src: str(value.src), alt: str(value.alt) };
  return null;
}

/** The section with the patch applied, as the section card's own fields would write it. */
export function writeShortField(block: Json, field: string, patch: ShortFieldPatch): Json | null {
  if (!readShortField(block, field)) return null;
  const at = holder(block, field);
  return at && at.replace({ ...at.value, ...patch });
}
