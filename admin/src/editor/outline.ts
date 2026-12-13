import type { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { Selection } from '@tiptap/pm/state';
import { NODE } from '../pt/convert';

export type OutlineHeading = {
  level: number;
  depth: number;
  text: string;
  pos: number;
  skipped: boolean;
};

function headingLevel(style: unknown): number {
  if (typeof style !== 'string') return 0;
  const match = /^h([1-6])$/.exec(style);
  return match?.[1] ? Number(match[1]) : 0;
}

export function buildOutline(doc: ProseMirrorNode): OutlineHeading[] {
  const raw: { level: number; text: string; pos: number; skipped: boolean }[] = [];
  // The entry title is the page's H1, so the first body heading should be at most H2.
  let previous = 1;

  doc.descendants((node, pos) => {
    if (node.type.name !== NODE.text) return;
    if (!node.attrs.listItem) {
      const level = headingLevel(node.attrs.style);
      if (level > 0) {
        const text = node.textBetween(0, node.content.size, ' ', ' ').replace(/\s+/g, ' ').trim();
        const skipped = level > previous + 1;
        previous = level;
        raw.push({ level, text, pos: pos + 1, skipped });
      }
    }
    return false;
  });

  const base = raw.some((h) => h.level === 1) ? 1 : 2;
  return raw.map((h) => ({ ...h, depth: Math.max(0, h.level - base) }));
}

export function sameOutline(a: readonly OutlineHeading[], b: readonly OutlineHeading[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const left = a[i];
    const right = b[i];
    if (
      !left ||
      !right ||
      left.level !== right.level ||
      left.depth !== right.depth ||
      left.text !== right.text ||
      left.pos !== right.pos ||
      left.skipped !== right.skipped
    ) {
      return false;
    }
  }
  return true;
}

export function resolveOutlineSelection(doc: ProseMirrorNode, pos: number): Selection {
  const clamped = Math.max(0, Math.min(pos, doc.content.size));
  return Selection.near(doc.resolve(clamped), 1);
}
