import type { Editor } from '@tiptap/core';
import { NODE } from './convert';

// The one list of block types. The slash menu and the toolbar's block select
// both read it, so a new type appears in both.
export type BlockType = {
  id: string;
  label: string;
  keywords: string;
} & ({ kind: 'text'; attrs: { style: string; listItem: string | null; level: number | null } } | { kind: 'image' });

export const BLOCK_TYPES: readonly BlockType[] = [
  { id: 'paragraph', label: 'Paragraph', keywords: 'text p normal', kind: 'text', attrs: { style: 'normal', listItem: null, level: null } },
  { id: 'h2', label: 'Heading 2', keywords: 'title heading h2', kind: 'text', attrs: { style: 'h2', listItem: null, level: null } },
  { id: 'h3', label: 'Heading 3', keywords: 'subtitle heading h3', kind: 'text', attrs: { style: 'h3', listItem: null, level: null } },
  { id: 'h4', label: 'Heading 4', keywords: 'heading h4', kind: 'text', attrs: { style: 'h4', listItem: null, level: null } },
  { id: 'quote', label: 'Quote', keywords: 'blockquote citation', kind: 'text', attrs: { style: 'blockquote', listItem: null, level: null } },
  { id: 'bullet', label: 'Bulleted list', keywords: 'ul unordered list bullet', kind: 'text', attrs: { style: 'normal', listItem: 'bullet', level: 1 } },
  { id: 'number', label: 'Numbered list', keywords: 'ol ordered list number', kind: 'text', attrs: { style: 'normal', listItem: 'number', level: 1 } },
  { id: 'image', label: 'Image', keywords: 'picture photo media', kind: 'image' },
];

export function matchBlockTypes(query: string): BlockType[] {
  const q = query.trim().toLowerCase();
  if (!q) return [...BLOCK_TYPES];
  return BLOCK_TYPES.filter((t) => t.label.toLowerCase().includes(q) || t.keywords.includes(q));
}

// The block type of the text block holding the cursor, or null on an image or
// an unsupported block.
export function activeBlockType(editor: Editor): BlockType | null {
  const node = editor.state.selection.$from.parent;
  if (node.type.name !== NODE.text) return null;
  const style = node.attrs.style ?? 'normal';
  const listItem = node.attrs.listItem ?? null;
  return (
    BLOCK_TYPES.find((t) => t.kind === 'text' && t.attrs.listItem === listItem && (listItem !== null || t.attrs.style === style)) ??
    null
  );
}

export function applyTextType(editor: Editor, type: BlockType) {
  if (type.kind !== 'text') return;
  // Only list items have a kind.
  const attrs = type.attrs.listItem === null ? { ...type.attrs, itemKind: null } : type.attrs;
  editor.chain().focus().updateAttributes(NODE.text, attrs).run();
}

// The kind of the list item holding the cursor ("" when it has none), or null outside a list.
export function activeItemKind(editor: Editor): string | null {
  const { type, attrs } = editor.state.selection.$from.parent;
  if (type.name !== NODE.text || typeof attrs.listItem !== 'string') return null;
  return typeof attrs.itemKind === 'string' ? attrs.itemKind : '';
}

export function applyItemKind(editor: Editor, kind: string) {
  editor.chain().focus().updateAttributes(NODE.text, { itemKind: kind || null }).run();
}

// The choices of the item-kind menu. A kind written by another version stays
// selected under a name instead of showing its stored value as if it were one.
export function itemKindChoices(kind: string): { value: string; label: string }[] {
  const choices = [
    { value: '', label: 'Plain item' },
    { value: 'check', label: 'Check' },
    { value: 'caveat', label: 'Caveat' },
  ];
  return choices.some((choice) => choice.value === kind) ? choices : [...choices, { value: kind, label: 'Other kind' }];
}

export type ImageAttrs = { src: string; alt: string; decorative: boolean | null; width: number; height: number };

export function insertImage(editor: Editor, attrs: ImageAttrs) {
  editor.chain().focus().insertContent({ type: NODE.image, attrs }).run();
}
