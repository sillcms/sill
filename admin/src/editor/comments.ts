import type { Node as ProseMirrorNode } from '@tiptap/pm/model';
import { type EditorState, Plugin, PluginKey } from '@tiptap/pm/state';
import { Decoration, DecorationSet } from '@tiptap/pm/view';
import { NODE } from '../pt/convert';
import type { ReviewThread, ThreadAnchor } from '../review';

// A block's text as the API reads it: its spans joined, a hard break being the
// "\n" the converter writes into the span. In a text block every inline node,
// text or hard break, is one position per character, so a position inside the
// block minus the block's start is an offset into this text.
export function blockText(block: ProseMirrorNode): string {
  return block.textBetween(0, block.content.size, '', '\n');
}

// What a selection can be commented on as: the top-level block it sits in and
// the quoted text with its offsets. key is null for a block the editor added
// since the body was loaded; the block gets its key when the body is saved.
export type SelectionAnchor = { index: number; key: string | null; quote: string; start: number; end: number };

export type AnchorResult = { ok: true; anchor: SelectionAnchor } | { ok: false; reason: string };

export const NO_SELECTION = 'Select some text in the body to comment on it.';
export const TWO_BLOCKS = 'A comment quotes text from one block. Select text within a single paragraph.';
export const NO_KEY = 'This block has no key, so a comment cannot be attached to it.';

export function selectionAnchor(doc: ProseMirrorNode, from: number, to: number): AnchorResult {
  if (from === to) return { ok: false, reason: NO_SELECTION };
  const $from = doc.resolve(from);
  const $to = doc.resolve(to);
  if ($from.depth < 1 || $to.depth < 1) return { ok: false, reason: NO_SELECTION };
  if ($from.index(0) !== $to.index(0)) return { ok: false, reason: TWO_BLOCKS };
  const block = $from.node(1);
  if (block.type.name !== NODE.text) return { ok: false, reason: NO_SELECTION };
  const start = from - $from.start(1);
  const end = to - $from.start(1);
  const quote = blockText(block).slice(start, end);
  if (quote.trim() === '') return { ok: false, reason: NO_SELECTION };
  const key = typeof block.attrs.key === 'string' ? block.attrs.key : null;
  // A block loaded without a _key keeps none on save; only blocks added in the
  // editor get one then.
  if (key === null && Array.isArray(block.attrs.order)) return { ok: false, reason: NO_KEY };
  return { ok: true, anchor: { index: $from.index(0), key, quote, start, end } };
}

// Where an anchor's quote is in the document now: at its offsets when the text
// there still matches, else its first appearance in the block, as the API
// looks for it anywhere in the block. Null when the block or the quote is gone.
export function anchorRange(doc: ProseMirrorNode, anchor: ThreadAnchor): { from: number; to: number } | null {
  let found: { from: number; to: number } | null = null;
  doc.forEach((block, offset) => {
    if (found || block.type.name !== NODE.text || block.attrs.key !== anchor.block_id || anchor.quote === '') return;
    const text = blockText(block);
    const at = text.slice(anchor.start, anchor.end) === anchor.quote ? anchor.start : text.indexOf(anchor.quote);
    if (at < 0) return;
    const from = offset + 1 + at;
    found = { from, to: from + anchor.quote.length };
  });
  return found;
}

// Open threads' quotes are decorations: they show in the body without being
// written into it, so the saved body never carries them.
export const commentMarksKey = new PluginKey<CommentMarks>('commentMarks');

type CommentMarks = { threads: Pick<ReviewThread, 'id' | 'anchor'>[]; active: string | null };

export function commentMarksPlugin(): Plugin<CommentMarks> {
  return new Plugin<CommentMarks>({
    key: commentMarksKey,
    state: {
      init: () => ({ threads: [], active: null }),
      apply: (tr, prev) => {
        const next: Partial<CommentMarks> | undefined = tr.getMeta(commentMarksKey);
        return next ? { ...prev, ...next } : prev;
      },
    },
    props: {
      decorations: (state: EditorState) => {
        const marks = commentMarksKey.getState(state);
        if (!marks || marks.threads.length === 0) return DecorationSet.empty;
        const decorations: Decoration[] = [];
        for (const t of marks.threads) {
          const range = anchorRange(state.doc, t.anchor);
          if (!range) continue;
          decorations.push(
            Decoration.inline(range.from, range.to, {
              class: t.id === marks.active ? 'ed-cmark ed-cmark-on' : 'ed-cmark',
              'data-thread': t.id,
            }),
          );
        }
        return DecorationSet.create(state.doc, decorations);
      },
    },
  });
}

// The open thread whose marked text holds pos, for a click in the body.
export function threadAt(state: EditorState, pos: number): string | null {
  const marks = commentMarksKey.getState(state);
  for (const t of marks?.threads ?? []) {
    const range = anchorRange(state.doc, t.anchor);
    if (range && pos >= range.from && pos <= range.to) return t.id;
  }
  return null;
}

// Whether two selections quote the same text of the same block. A comment
// started on one selection is not opened on another that the editor moved to
// while its edits were saving.
export function sameSelection(a: SelectionAnchor, b: SelectionAnchor): boolean {
  return a.index === b.index && a.quote === b.quote && a.start === b.start && a.end === b.end;
}
