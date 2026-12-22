// Typing in a text field on the live preview's page (#786). One element is
// editable at a time, as plain text, from the admin's edit-text message until
// Enter, Escape or a loss of focus.

import { type HistoryStep, historyStep } from "./live-edit-protocol";

/** Marks the element being typed in; the layer's document stylesheet styles it. */
export const TYPING = "data-sill-typing";

// pre-wrap keeps the browser from turning typed spaces into no-break ones and
// shows a multi-line field's line breaks while it is edited.
export const TYPING_CSS = `[${TYPING}] { white-space: pre-wrap !important; cursor: text !important; user-select: text !important; outline: 2px solid #2563eb !important; outline-offset: 3px !important; }`;

/** The element that holds a marked field's text itself: in a linked card title the link, so typing never removes it. */
export function textHolder(marked: HTMLElement): HTMLElement {
  let el = marked;
  for (;;) {
    const only = el.children.length === 1 ? el.children[0] : undefined;
    const ownText = [...el.childNodes].some((node) => node instanceof Text && node.data.trim() !== "");
    if (!(only instanceof HTMLElement) || only.nodeName === "BR" || ownText) return el;
    el = only;
  }
}

/**
 * The text in an element as the form's field would hold it. Browsers put the
 * lines of a multi-line paste in blocks, and end a line that would otherwise
 * be empty with one extra break to give it height, so each run of text between
 * block edges is a line and its last break is not part of the text. A single
 * last break is no exception: Chromium and WebKit leave "a\n" after Enter and
 * Backspace, where a form field holds "a".
 */
export function readText(el: Element): string {
  const lines: string[] = [];
  let run: string | null = null;
  const endRun = () => {
    if (run !== null) lines.push(run.replace(/\n$/, ""));
    run = null;
  };
  const walk = (parent: Node) => {
    for (const node of parent.childNodes) {
      if (node instanceof Text) {
        if (node.data !== "") run = (run ?? "") + node.data;
      } else if (node.nodeName === "BR") run = `${run ?? ""}\n`;
      else {
        const block = node.nodeName === "DIV" || node.nodeName === "P";
        if (block) endRun();
        walk(node);
        if (block) endRun();
      }
    }
  };
  walk(el);
  endRun();
  return lines.join("\n");
}

export function writeText(el: Element, text: string): void {
  el.textContent = text.endsWith("\n") ? `${text}\n` : text;
}

function putCaret(el: Element, at: number) {
  const node = el.firstChild;
  getSelection()?.collapse(node ?? el, node instanceof Text ? Math.min(Math.max(at, 0), node.length) : 0);
}

// The number of characters after the caret. An edit the admin cuts short
// changes only what comes before the caret, so this place stays right.
function afterCaret(el: Element): number {
  const selection = getSelection();
  if (!selection?.focusNode || !el.contains(selection.focusNode)) return 0;
  const range = document.createRange();
  range.selectNodeContents(el);
  range.setStart(selection.focusNode, selection.focusOffset);
  return range.toString().length;
}

function caretFromPoint(x: number, y: number): { node: Node; offset: number } | null {
  if ("caretPositionFromPoint" in document) {
    const at = document.caretPositionFromPoint(x, y);
    return at && { node: at.offsetNode, offset: at.offset };
  }
  // Safari before 26.2 has only the older call.
  const legacy: { caretRangeFromPoint?: (x: number, y: number) => Range | null } = document;
  const range = legacy.caretRangeFromPoint?.(x, y);
  return range ? { node: range.startContainer, offset: range.startOffset } : null;
}

export type TextEditor = {
  el: HTMLElement;
  /** Shows the admin's text and keeps the caret; false while an input method is in the middle of a word, which it leaves alone. */
  set: (text: string) => boolean;
  stop: () => void;
};

export function editText(
  el: HTMLElement,
  options: {
    text: string;
    name: string;
    multiline: boolean;
    // Where the click that started it landed, in the viewport.
    point: { x: number; y: number };
    onInput: (text: string) => void;
    // byKey is false when focus left the element.
    onEnd: (byKey: boolean) => void;
    // The admin's history takes the place of the browser's own.
    onHistory: (step: HistoryStep) => void;
  },
): TextEditor {
  const { multiline } = options;
  const attributes = { contenteditable: "plaintext-only", role: "textbox", "aria-label": options.name, "aria-multiline": String(multiline), [TYPING]: "" };
  const before: [string, string | null][] = Object.keys(attributes).map((name) => [name, el.getAttribute(name)]);
  const listeners = new AbortController();
  const { signal } = listeners;
  let composing = false;
  // Space presses a summary (an FAQ question), typed in or not.
  const toggles = el.closest("summary") !== null;

  function end(byKey: boolean) {
    if (signal.aborted) return;
    listeners.abort();
    options.onEnd(byKey);
    for (const [name, value] of before) {
      if (value === null) el.removeAttribute(name);
      else el.setAttribute(name, value);
    }
  }

  for (const [name, value] of Object.entries(attributes)) el.setAttribute(name, value);
  // Browsers without plaintext-only read it as not editable. The paste, drop
  // and beforeinput handlers below keep markup out there.
  if (el.isContentEditable === false) el.setAttribute("contenteditable", "true");
  if (readText(el) !== options.text) writeText(el, options.text);
  el.focus({ preventScroll: true });
  const at = caretFromPoint(options.point.x, options.point.y);
  if (at && el.contains(at.node)) getSelection()?.collapse(at.node, at.offset);
  else putCaret(el, options.text.length);

  el.addEventListener("input", () => options.onInput(readText(el)), { signal });
  el.addEventListener("compositionstart", () => (composing = true), { signal });
  el.addEventListener(
    "compositionend",
    () => {
      composing = false;
      // The admin's answers were ignored meanwhile; this asks for it again.
      options.onInput(readText(el));
    },
    { signal },
  );
  el.addEventListener(
    "beforeinput",
    (e) => {
      // The browser's menus undo without a key press.
      const step = e.inputType === "historyUndo" ? "undo" : e.inputType === "historyRedo" ? "redo" : null;
      if (step) options.onHistory(step);
      if (step || e.inputType.startsWith("format")) e.preventDefault();
    },
    { signal },
  );
  el.addEventListener("drop", (e) => e.preventDefault(), { signal });
  el.addEventListener(
    "paste",
    (e) => {
      e.preventDefault();
      const plain = e.clipboardData?.getData("text/plain").replace(/\r\n?/g, "\n") ?? "";
      // execCommand is the one way to insert that the browser's own undo covers.
      if (plain) document.execCommand("insertText", false, multiline ? plain : plain.replace(/\n+/g, " "));
    },
    { signal },
  );
  el.addEventListener(
    "keydown",
    (e) => {
      // Keys typed here are text, not the layer's or the theme's shortcuts.
      e.stopPropagation();
      // Safari sends the Enter that confirms a word after compositionend, with keyCode 229.
      if (e.isComposing || e.keyCode === 229) return;
      const step = historyStep(e);
      if (step) {
        e.preventDefault();
        options.onHistory(step);
        return;
      }
      if (e.key === " " && toggles) {
        e.preventDefault();
        document.execCommand("insertText", false, " ");
        return;
      }
      if (e.key !== "Escape" && (e.key !== "Enter" || multiline)) return;
      e.preventDefault();
      end(true);
    },
    { signal },
  );
  el.addEventListener("keyup", (e) => toggles && e.key === " " && e.preventDefault(), { signal });
  el.addEventListener("blur", () => end(false), { signal });

  return {
    el,
    set(text) {
      if (composing) return false;
      if (readText(el) === text) return true;
      const after = afterCaret(el);
      writeText(el, text);
      putCaret(el, (el.textContent?.length ?? 0) - after);
      return true;
    },
    stop: () => end(false),
  };
}
