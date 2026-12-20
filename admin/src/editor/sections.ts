// Page sections in the body editor: the seven types the API accepts (see
// "Page sections" in docs/reference/api.md), their starter content, and the
// transactions that add, move, change, duplicate and remove one. A section is
// one ptSection node holding its stored object, so the editor's own history
// covers undo and redo and the body's autosave sees every change.

import type { Node as PMNode } from '@tiptap/pm/model';
import { isHistoryTransaction } from '@tiptap/pm/history';
import type { EditorState, Transaction } from '@tiptap/pm/state';
import { ReplaceStep } from '@tiptap/pm/transform';
import { NODE, type PTObject } from '../pt/convert';

export type Json = Record<string, unknown>;

export type SectionType = {
  type: string;
  label: string;
  description: string;
  anchor: string;
  starter: () => Json;
};

let keySource = () => Math.random().toString(36).slice(2, 10);
// Tests pin generated keys.
export function setSectionKeySource(next: () => string) {
  keySource = next;
}

const textBlock = (text: string): Json => ({
  _type: 'block',
  _key: keySource(),
  style: 'normal',
  markDefs: [],
  children: [{ _type: 'span', _key: keySource(), text, marks: [] }],
});

export const SECTION_TYPES: readonly SectionType[] = [
  {
    type: 'sectionHero',
    label: 'Hero',
    description: 'A large heading with a subheading, an image and up to two buttons.',
    anchor: 'hero',
    starter: () => ({ heading: 'A clear headline', subheading: 'One sentence on what you offer.', buttons: [] }),
  },
  {
    type: 'sectionColumns',
    label: 'Columns',
    description: 'Two or three columns of text, images and other blocks.',
    anchor: 'columns',
    starter: () => ({ columns: [{ blocks: [] }, { blocks: [] }] }),
  },
  {
    type: 'sectionCards',
    label: 'Cards',
    description: 'Two to six cards, each with a title, text, an image and a link.',
    anchor: 'cards',
    starter: () => ({
      heading: '',
      cards: [
        { title: 'First card', text: '' },
        { title: 'Second card', text: '' },
        { title: 'Third card', text: '' },
      ],
    }),
  },
  {
    type: 'sectionCta',
    label: 'Call to action',
    description: 'A heading, a line of text and one button.',
    anchor: 'cta',
    starter: () => ({ heading: 'Ready to start?', text: '', button: { text: 'Contact us', href: '/' } }),
  },
  {
    type: 'sectionFaq',
    label: 'FAQ',
    description: 'Questions with their answers, shown as expandable rows.',
    anchor: 'faq',
    starter: () => ({ heading: 'Questions', items: [{ question: 'A question people ask?', answer: [textBlock('The answer.')] }] }),
  },
  {
    type: 'sectionQuote',
    label: 'Quote',
    description: 'A quote with the name, role and photo of the person.',
    anchor: 'quote',
    starter: () => ({ quote: 'A short quote from someone you worked with.', name: '', role: '' }),
  },
  {
    type: 'sectionLogos',
    label: 'Logos',
    description: 'A row of logos, each with an optional link. Add at least one.',
    anchor: 'logos',
    starter: () => ({ heading: '', logos: [] }),
  },
];

export function sectionType(type: unknown): SectionType | undefined {
  return SECTION_TYPES.find((t) => t.type === type);
}

export const isSectionType = (type: unknown): boolean => sectionType(type) !== undefined;

// ---- reading stored values without casts --------------------------------------

export const isObject = (v: unknown): v is Json => typeof v === 'object' && v !== null && !Array.isArray(v);
export const str = (v: unknown): string => (typeof v === 'string' ? v : '');
export const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);
export const objects = (v: unknown): Json[] => list(v).filter(isObject);
export const settingsOf = (section: Json): Json => (isObject(section.settings) ? section.settings : {});

function blockText(block: Json): string {
  return objects(block.children)
    .map((c) => str(c.text))
    .join('');
}

// The visible text of a section in reading order, the fields sectionText in
// the API reads.
export function sectionText(s: Json): string[] {
  const out: string[] = [];
  const add = (v: unknown) => {
    const t = str(v).trim();
    if (t) out.push(t);
  };
  const blocks = (v: unknown) => objects(v).forEach((b) => add(blockText(b)));
  switch (s._type) {
    case 'sectionHero':
      add(s.heading);
      add(s.subheading);
      objects(s.buttons).forEach((b) => add(b.text));
      break;
    case 'sectionColumns':
      objects(s.columns).forEach((c) => blocks(c.blocks));
      break;
    case 'sectionCards':
      add(s.heading);
      objects(s.cards).forEach((c) => {
        add(c.title);
        add(c.text);
      });
      break;
    case 'sectionCta':
      add(s.heading);
      add(s.text);
      if (isObject(s.button)) add(s.button.text);
      break;
    case 'sectionFaq':
      add(s.heading);
      objects(s.items).forEach((i) => {
        add(i.question);
        blocks(i.answer);
      });
      break;
    case 'sectionQuote':
      add(s.quote);
      add(s.name);
      add(s.role);
      break;
    case 'sectionLogos':
      add(s.heading);
      objects(s.logos).forEach((l) => add(l.alt));
      break;
  }
  return out;
}

function hasImage(s: Json): boolean {
  if (isObject(s.image) || isObject(s.photo)) return true;
  if (objects(s.cards).some((c) => isObject(c.image))) return true;
  if (objects(s.logos).length > 0) return true;
  return objects(s.columns).some((c) => objects(c.blocks).some((b) => b._type !== 'block'));
}

// The one-line summary a collapsed section shows: its type and first text.
export function sectionSummary(s: Json): string {
  const label = sectionType(s._type)?.label ?? str(s._type);
  const first = sectionText(s)[0];
  return first ? `${label}: ${first}` : label;
}

// Fields that are not the section's content.
const NOT_CONTENT = new Set(['_key', 'settings', 'collapsed']);

function contentOf(s: Json): string {
  return JSON.stringify(
    Object.keys(s)
      .filter((k) => !NOT_CONTENT.has(k))
      .sort()
      .map((k) => [k, s[k]]),
    (k, v) => (k === '_key' ? undefined : v),
  );
}

// A section holds content when someone wrote in it: it has text or an image
// and differs from the starter content it was added with.
export function sectionHasContent(s: Json): boolean {
  if (sectionText(s).length === 0 && !hasImage(s)) return false;
  const type = sectionType(s._type);
  if (!type) return true;
  return contentOf(s) !== contentOf({ _type: type.type, ...type.starter() });
}

// ---- anchors --------------------------------------------------------------------

const ANCHOR = /^[A-Za-z][A-Za-z0-9_-]{0,63}$/;
export const validAnchor = (id: string) => ANCHOR.test(id);

// The first of base, base-2, base-3 … no other section uses.
export function uniqueAnchor(base: string, taken: ReadonlySet<string>): string {
  const root = base.replace(/-\d+$/, '') || 'section';
  if (!taken.has(root)) return root;
  for (let n = 2; ; n++) {
    const id = `${root.slice(0, 60)}-${n}`;
    if (!taken.has(id)) return id;
  }
}

export function newSection(type: SectionType, taken: ReadonlySet<string>): Json {
  return { _type: type.type, _key: keySource(), ...type.starter(), settings: { anchorId: uniqueAnchor(type.anchor, taken) } };
}

// A copy with new keys and an anchor id no other section has.
export function duplicateSection(s: Json, taken: ReadonlySet<string>): Json {
  const copy: Json = JSON.parse(JSON.stringify(s));
  copy._key = keySource();
  const base = str(settingsOf(s).anchorId) || sectionType(s._type)?.anchor || 'section';
  copy.settings = { ...settingsOf(copy), anchorId: uniqueAnchor(base, taken) };
  return copy;
}

// ---- the sections in a document ------------------------------------------------

export type SectionAt = { pos: number; node: PMNode; block: Json };

export function sectionsIn(doc: PMNode): SectionAt[] {
  const out: SectionAt[] = [];
  doc.forEach((node, pos) => {
    if (node.type.name === NODE.section && isObject(node.attrs.block)) out.push({ pos, node, block: node.attrs.block });
  });
  return out;
}

// Where the section holding exactly this stored value sits now, or null when
// the document no longer has it (deleted, replaced or edited since).
export function positionOfSection(doc: PMNode, block: Json): number | null {
  return sectionsIn(doc).find((s) => s.block === block)?.pos ?? null;
}

export function anchorsIn(doc: PMNode, except?: number): Set<string> {
  const taken = new Set<string>();
  for (const s of sectionsIn(doc)) {
    const id = str(settingsOf(s.block).anchorId);
    if (id && s.pos !== except) taken.add(id);
  }
  return taken;
}

// A new body opens as one empty paragraph that saves as nothing; the first
// section takes its place instead of following it.
function onlyNewEmptyParagraph(doc: PMNode): boolean {
  const only = doc.childCount === 1 ? doc.firstChild : null;
  return only !== null && only.type.name === NODE.text && !Array.isArray(only.attrs.order) && only.content.size === 0;
}

function sectionNode(state: EditorState, block: Json): PMNode {
  const type = state.schema.nodes[NODE.section];
  if (!type) throw new Error('the editor schema has no section node');
  return type.create({ block });
}

export function insertSection(state: EditorState, block: Json): Transaction {
  const node = sectionNode(state, block);
  const { doc, tr } = state;
  if (onlyNewEmptyParagraph(doc)) return tr.replaceWith(0, doc.content.size, node);
  return tr.insert(doc.content.size, node);
}

// Insert a stored section back at a top-level index, for Undo after a delete.
export function restoreSection(state: EditorState, block: Json, index: number): Transaction {
  const node = sectionNode(state, block);
  const { doc, tr } = state;
  if (onlyNewEmptyParagraph(doc)) return tr.replaceWith(0, doc.content.size, node);
  let pos = 0;
  for (let i = 0; i < Math.min(index, doc.childCount); i++) pos += doc.child(i).nodeSize;
  return tr.insert(pos, node);
}

// Which stored section a node holds: its _key, or its whole value when it has none.
const identity = (block: Json): string => (typeof block._key === 'string' ? block._key : JSON.stringify(block));

// The toast's Undo: puts a deleted section back unless the document already
// has it again (the body's own undo restored it), and gives it a free anchor
// id when another section took its old one meanwhile.
export function restoreDeleted(state: EditorState, block: Json, index: number): Transaction | null {
  const id = identity(block);
  if (sectionsIn(state.doc).some((s) => identity(s.block) === id)) return null;
  const anchor = str(settingsOf(block).anchorId);
  const taken = anchorsIn(state.doc);
  const restored = anchor && taken.has(anchor) ? { ...block, settings: { ...settingsOf(block), anchorId: uniqueAnchor(anchor, taken) } } : block;
  return restoreSection(state, restored, index);
}

export function updateSection(state: EditorState, pos: number, block: Json): Transaction {
  return state.tr.setNodeMarkup(pos, undefined, { block });
}

// Marks a transaction that removes a section on purpose: the section card's
// delete, after its confirmation. Other removals of a section with content
// wait for the confirmation (see guardedRemoval).
export const SECTION_DELETE = 'sillSectionDelete';

export function removeSection(state: EditorState, pos: number): Transaction {
  const node = state.doc.nodeAt(pos);
  const tr = state.tr.setMeta(SECTION_DELETE, true);
  if (!node) return tr;
  // The body needs one block; removing the last leaves a new empty paragraph.
  const paragraph = state.schema.nodes[NODE.text];
  if (state.doc.childCount === 1 && paragraph) return tr.replaceWith(0, state.doc.content.size, paragraph.create());
  return tr.delete(pos, pos + node.nodeSize);
}

// The position, before the transaction, of the first section with content the
// transaction would remove without the card's confirmation: Backspace or
// Delete on a selected section, joining a paragraph into one, cutting or
// typing over a range. Null when it removes none. Moves keep the section, and
// undo and redo replay what the editor already did.
export function guardedRemoval(tr: Transaction): number | null {
  if (!tr.docChanged || tr.getMeta(SECTION_DELETE) === true || isHistoryTransaction(tr)) return null;
  const kept = new Set(sectionsIn(tr.doc).map((s) => identity(s.block)));
  const updated = updatesIn(tr);
  const survives = (block: Json): boolean => {
    let id = identity(block);
    // Each step renames a section at most once, so the chain ends.
    for (let i = 0; i <= tr.steps.length && !kept.has(id); i++) {
      const next = updated.get(id);
      if (next === undefined) return false;
      id = next;
    }
    return kept.has(id);
  };
  const gone = sectionsIn(tr.before).find((s) => !survives(s.block) && sectionHasContent(s.block));
  return gone ? gone.pos : null;
}

// The sections a transaction edits in place, from the identity before each
// edit to the one after it. Changing a section's value (updateSection) swaps
// its node for one of the same type at the same place; a section without a
// _key then has a new identity, but it is the same section, not a deleted one.
function updatesIn(tr: Transaction): Map<string, string> {
  const out = new Map<string, string>();
  tr.steps.forEach((step, i) => {
    const doc = tr.docs[i];
    if (!doc || !(step instanceof ReplaceStep)) return;
    const { from, to, slice } = step;
    const old = doc.nodeAt(from);
    const next = slice.openStart === 0 && slice.openEnd === 0 && slice.content.childCount === 1 ? slice.content.firstChild : null;
    if (!old || !next || from + old.nodeSize !== to) return;
    if (old.type.name !== NODE.section || next.type.name !== NODE.section) return;
    const a = old.attrs.block;
    const b = next.attrs.block;
    if (!isObject(a) || !isObject(b) || a._type !== b._type || a._key !== b._key) return;
    out.set(identity(a), identity(b));
  });
  return out;
}

export function topIndex(doc: PMNode, pos: number): number {
  let at = 0;
  let index = 0;
  while (index < doc.childCount && at < pos) at += doc.child(index++).nodeSize;
  return index;
}

// Moves the section at position `from` among the sections to position `to`,
// jumping over any other blocks between them.
export function moveSection(state: EditorState, from: number, to: number): Transaction | null {
  const all = sectionsIn(state.doc);
  const a = all[from];
  const b = all[to];
  if (!a || !b || from === to) return null;
  const tr = state.tr.delete(a.pos, a.pos + a.node.nodeSize);
  const target = to > from ? tr.mapping.map(b.pos + b.node.nodeSize) : b.pos;
  return tr.insert(target, a.node);
}

export function duplicateAt(state: EditorState, pos: number): Transaction | null {
  const node = state.doc.nodeAt(pos);
  if (!node || !isObject(node.attrs.block)) return null;
  const copy = duplicateSection(node.attrs.block, anchorsIn(state.doc));
  return state.tr.insert(pos + node.nodeSize, sectionNode(state, copy));
}

// ---- screen reader text for moves ----------------------------------------------

export const liftedText = (label: string, at: number, total: number) =>
  `${label} lifted, position ${at + 1} of ${total}. Arrow keys move it, Space drops it, Escape cancels.`;
export const movedText = (at: number, total: number) => `moved to position ${at + 1} of ${total}`;
export const droppedText = (label: string, at: number, total: number) => `${label} dropped at position ${at + 1} of ${total}.`;
export const cancelledText = (label: string, at: number, total: number) =>
  `Move cancelled. ${label} is back at position ${at + 1} of ${total}.`;

export type { PTObject };
