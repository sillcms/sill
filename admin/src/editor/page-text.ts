import { knownField } from './liveEditProtocol';
import { isObject, type Json, MAX_BADGE, MAX_CELL_TEXT, MAX_LINK_LABEL, MAX_SECTION_LABEL, objects, str, trimSpace } from './sections';

// The short text fields an editor types on the live preview's page (#786).
// Buttons and images open a popover there instead (short-fields.ts).

const BUTTON = /^(buttons\.\d+|button)\.text$/;
const IMAGE = /(^|\.)alt$/;
const CELL = /\.cells\.\d+\.text$/;
// The fields the form shows as a multi-line box.
const MULTILINE = /^(subheading|text|quote|intro|cards\.\d+\.text)$/;
// The fields the form drops from the section when they are emptied.
const DROPPED_EMPTY = /^(label|rows\.\d+\.note|(cards|items)\.\d+\.badge|cards\.\d+\.linkLabel)$/;

type Limit = { max: number; count: (text: string) => number };
const plain = (text: string) => [...text].length;
const trimmed = (text: string) => plain(trimSpace(text));

// The API counts a comparison cell as written and the other texts trimmed.
function limitOf(field: string): Limit {
  if (field === 'label') return { max: MAX_SECTION_LABEL, count: trimmed };
  if (field.endsWith('.badge')) return { max: MAX_BADGE, count: trimmed };
  if (field.endsWith('.linkLabel')) return { max: MAX_LINK_LABEL, count: trimmed };
  return { max: CELL.test(field) ? MAX_CELL_TEXT : Infinity, count: plain };
}

function holderOf(block: Json, field: string): { holder: Json; key: string } | null {
  const path = field.split('.');
  const key = path.pop();
  if (key === undefined) return null;
  let holder = block;
  while (path.length > 0) {
    const next = holder[path.shift() ?? ''];
    const item = Array.isArray(next) ? objects(next)[Number(path.shift())] : next;
    if (!isObject(item)) return null;
    holder = item;
  }
  return { holder, key };
}

// Only what holder is in is copied: toEditor finds the removed links of a text by its block.
function replaced(value: unknown, holder: Json, next: Json): unknown {
  if (value === holder) return next;
  if (Array.isArray(value)) {
    const items = value.map((item) => replaced(item, holder, next));
    return items.some((item, i) => item !== value[i]) ? items : value;
  }
  if (!isObject(value)) return value;
  const entries = Object.entries(value).map(([k, v]) => [k, replaced(v, holder, next)] as const);
  return entries.some(([k, v]) => v !== value[k]) ? Object.fromEntries(entries) : value;
}

/** The text of a field typed on the page, or null when the section has no such field or it takes no typing there. */
export function readPageText(block: Json, field: string): string | null {
  if (!knownField(block._type, field) || BUTTON.test(field) || IMAGE.test(field)) return null;
  const at = holderOf(block, field);
  if (!at || (CELL.test(field) && at.holder.value !== 'text')) return null;
  return str(at.holder[at.key]);
}

function shared(a: readonly string[], b: readonly string[]): { start: number; end: number } {
  const most = Math.min(a.length, b.length);
  let start = 0;
  while (start < most && a[start] === b[start]) start++;
  let end = 0;
  while (end < most - start && a.at(-1 - end) === b.at(-1 - end)) end++;
  return { start, end };
}

/** The change an editor made from one text to another, made to a third text that also came from the first. */
export function rebased(from: string, to: string, onto: string): string {
  const [was, typed, now] = [[...from], [...to], [...onto]];
  const mine = shared(was, typed);
  const theirs = shared(was, now);
  // A place in was, as a place in now. Inside what now replaced, it is the end of that.
  const place = (at: number) => (at < was.length - theirs.end ? Math.min(at, theirs.start) : at + now.length - was.length);
  return [...now.slice(0, place(mine.start)), ...typed.slice(mine.start, typed.length - mine.end), ...now.slice(place(was.length - mine.end))].join('');
}

// next with what was inserted into was cut to fit, as an input's maxlength
// does. A text already over the limit may shrink but not grow.
function fitted(was: string, next: string, { max, count }: Limit): string {
  const most = Math.max(max, count(was));
  const after = [...next];
  const { start, end } = shared([...was], after);
  const tail = after.length - end;
  const extra = count(next) - most;
  if (extra <= 0) return next;
  const rest = after.slice(tail).join('');
  let cut = tail;
  // Spaces that end the text are outside the trimmed count, so cutting them alone would not shorten it.
  if (count === trimmed && trimSpace(rest) === '') {
    while (cut > start && trimSpace(after[cut - 1] ?? '') === '') cut--;
  }
  return after.slice(0, Math.max(start, cut - extra)).join('') + rest;
}

/**
 * The section with text typed on the page in the field, stored as the form's
 * own field stores it, and the text it now holds: one line in a single-line
 * field, and never more than the field's limit. Null when it takes no typing.
 */
export function writePageText(block: Json, field: string, text: string): { block: Json; text: string } | null {
  const was = readPageText(block, field);
  const at = holderOf(block, field);
  if (was === null || !at) return null;
  const lines = text.replace(/\r\n?/g, '\n');
  const stored = fitted(was, MULTILINE.test(field) ? lines : lines.replace(/\n+/g, ' '), limitOf(field));
  const holder: Json = { ...at.holder, [at.key]: stored };
  if (stored === '' && DROPPED_EMPTY.test(field)) delete holder[at.key];
  const next = replaced(block, at.holder, holder);
  return isObject(next) ? { block: next, text: stored } : null;
}

/** Every text the page draws for the section by its field path, button texts included. */
export function pageTexts(block: Json): Map<string, string> {
  const out = new Map<string, string>();
  const walk = (value: unknown, path: string) => {
    if (typeof value === 'string') {
      if (knownField(block._type, path) && !IMAGE.test(path)) out.set(path, value);
    } else if (Array.isArray(value)) objects(value).forEach((item, i) => walk(item, `${path}.${i}`));
    else if (isObject(value)) for (const [key, v] of Object.entries(value)) walk(v, path === '' ? key : `${path}.${key}`);
  };
  walk(block, '');
  return out;
}
