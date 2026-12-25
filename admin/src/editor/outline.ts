import type { Editor } from '@tiptap/core';
import type { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { Selection } from '@tiptap/pm/state';
import { NODE } from '../pt/convert';
import { type Heading, headingLevel, oneLine, sectionHeadings } from './headings';
import { isObject } from './sections';

export type OutlineHeading = Heading & {
  depth: number;
  // The start of a heading in the body, or the section that holds it.
  pos: number;
  skipped: boolean;
};

export function buildOutline(doc: ProseMirrorNode): OutlineHeading[] {
  const raw: (Heading & { pos: number })[] = [];
  doc.descendants((node, pos) => {
    if (node.type.name === NODE.section && isObject(node.attrs.block)) {
      raw.push(...sectionHeadings(node.attrs.block).map((h) => ({ ...h, pos })));
      return false;
    }
    if (node.type.name !== NODE.text) return;
    const level = node.attrs.listItem ? 0 : headingLevel(node.attrs.style);
    if (level > 0) raw.push({ level, text: oneLine(node.textBetween(0, node.content.size, ' ', ' ')), pos: pos + 1 });
    return false;
  });

  const base = raw.some((h) => h.level === 1) ? 1 : 2;
  // The entry title is the page's H1, so the first body heading should be at most H2.
  return raw.map((h, i) => ({ ...h, depth: Math.max(0, h.level - base), skipped: h.level > (raw[i - 1]?.level ?? 1) + 1 }));
}

export function sameOutline(a: readonly OutlineHeading[], b: readonly OutlineHeading[]): boolean {
  return a.length === b.length && JSON.stringify(a) === JSON.stringify(b);
}

export function resolveOutlineSelection(doc: ProseMirrorNode, pos: number): Selection {
  const clamped = Math.max(0, Math.min(pos, doc.content.size));
  return Selection.near(doc.resolve(clamped), 1);
}

export function putCursor(editor: Editor, pos: number) {
  const selection = resolveOutlineSelection(editor.state.doc, pos);
  if (editor.view.dom instanceof HTMLElement) editor.view.dom.focus({ preventScroll: true });
  editor.view.dispatch(editor.state.tr.setSelection(selection));
  const node = editor.view.nodeDOM(selection.$from.before());
  // To the centre, since bars cover the top of the page and, on a phone, the bottom.
  if (node instanceof HTMLElement) node.scrollIntoView({ block: 'center' });
}
