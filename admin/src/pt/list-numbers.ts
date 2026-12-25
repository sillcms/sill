import { Extension } from '@tiptap/core';
import type { Node as PMDocNode } from '@tiptap/pm/model';
import { Plugin } from '@tiptap/pm/state';
import { Decoration, DecorationSet } from '@tiptap/pm/view';
import { NODE } from './convert';

const MAX_LEVEL = 8;

// The editor keeps list items flat, so one list-item counter would run through
// every list. This nests them as toHTML in web/src/lib/portabletext.ts does and
// gives each numbered item the number its own <ol> has on the page.
function listNumbers(doc: PMDocNode): DecorationSet {
  const decorations: Decoration[] = [];
  const lists: { kind: 'number' | 'bullet'; count: number }[] = [];
  doc.forEach((node, offset) => {
    // A raw box may hold a text block, which the page still lists.
    const block: { _type?: unknown; listItem?: unknown; level?: unknown } =
      node.type.name === NODE.text ? { _type: 'block', ...node.attrs } : node.type.name === NODE.raw ? (node.attrs.block ?? {}) : {};
    const kind = block.listItem;
    if (block._type !== 'block' || (kind !== 'number' && kind !== 'bullet')) {
      lists.length = 0;
      return;
    }
    const requested = typeof block.level === 'number' ? Math.trunc(block.level) : 1;
    const level = Math.max(1, Math.min(requested, lists.length + 1, MAX_LEVEL));
    if (lists.length > level) lists.length = level;
    if (lists.length === level && lists[level - 1]?.kind !== kind) lists.pop();
    const list = lists[level - 1] ?? { kind, count: 0 };
    lists[level - 1] = list;
    list.count++;
    if (kind === 'number') decorations.push(Decoration.node(offset, offset + node.nodeSize, { style: `counter-set: list-item ${list.count}` }));
  });
  return DecorationSet.create(doc, decorations);
}

export const PtListNumbers = Extension.create({
  name: 'ptListNumbers',
  addProseMirrorPlugins: () => [new Plugin({ props: { decorations: (state) => listNumbers(state.doc) } })],
});
