// Minimal Portable Text to HTML renderer. Escapes all text; links allow only
// http(s), mailto, tel and site-relative URLs. Unknown block types render nothing
// and are reported, so a missing renderer is visible at build time.
import type { PTBlock, PTSpan } from "./cms";
import { mediaOutputHref } from "./media";
import { markDefinitions, textSpans } from "./pt-spans";

const esc = (s: string) =>
  s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);

// Browsers read a backslash as a slash and drop tabs and newlines, so "/\\evil"
// or "/\t/evil" would leave the site.
export const safeHref = (href = "") => {
  if (!/^(https?:|mailto:|tel:|\/(?!\/))/i.test(href) || /[\\\x00-\x1f\x7f]/.test(href)) return "#";
  return mediaOutputHref(href);
};

const decorators = new Map([["strong", "strong"], ["em", "em"], ["code", "code"], ["underline", "u"]]);
export const MAX_LIST_LEVEL = 8;
const styles = new Map([["normal", "p"], ["h2", "h2"], ["h3", "h3"], ["h4", "h4"], ["blockquote", "blockquote"]]);

export type PTImage = {
  src: string;
  alt: string;
  caption?: string | undefined;
  width: number;
  height: number;
  blurhash?: string | undefined;
  dominant_color?: string | undefined;
  version?: string | undefined;
};

export function imageBlock(block: PTBlock, allowedOrigin: string): PTImage | null {
  if (block._type !== "image" || !block.src || !Number.isInteger(block.width) || !Number.isInteger(block.height)) return null;
  if ((block.width ?? 0) <= 0 || (block.height ?? 0) <= 0) return null;
  let safe = block.src.startsWith("/media/");
  if (!safe) {
    try {
      const src = new URL(block.src);
      const origin = new URL(allowedOrigin);
      safe = src.origin === origin.origin && src.pathname.startsWith("/media/");
    } catch {
      safe = false;
    }
  }
  return safe
    ? { src: block.src, alt: block.alt ?? "", caption: block.caption, width: block.width!, height: block.height!, blurhash: block.blurhash, dominant_color: block.dominant_color, version: block.version }
    : null;
}

function spans(block: PTBlock): string {
  const defs = markDefinitions(block);
  return textSpans(block)
    .map((span: PTSpan) => {
      let html = esc(span.text ?? "").replace(/\n/g, "<br>");
      for (const mark of span.marks ?? []) {
        const tag = decorators.get(mark);
        if (tag) {
          html = `<${tag}>${html}</${tag}>`;
          continue;
        }
        const def = defs.get(mark);
        if (def?._type === "link") html = `<a href="${esc(safeHref(def.href))}">${html}</a>`;
      }
      return html;
    })
    .join("");
}

/** What a caveat item says before its text, to screen readers and in the Markdown copy. */
export const caveatWord = "Caveat";

function listItemOpen(kind: unknown): string {
  if (kind === "check") return '<li class="cms-item-check">';
  if (kind === "caveat") return `<li class="cms-item-caveat"><span class="cms-visually-hidden" lang="en">${caveatWord}: </span>`;
  return "<li>";
}

export function toHTML(blocks: PTBlock[], onUnknown: (type: string) => void = () => {}): string {
  let out = "";
  // One open list per level, innermost last; each has an open <li> that a
  // deeper list nests inside.
  const lists: string[] = [];
  const closeList = () => {
    out += `</li></${lists.pop()}>`;
  };
  for (const b of blocks) {
    const listTag = b.listItem === "number" ? "ol" : b.listItem === "bullet" ? "ul" : null;
    if (!listTag || b._type !== "block") {
      while (lists.length) closeList();
    }
    if (b._type !== "block") {
      onUnknown(b._type);
      continue;
    }
    if (listTag) {
      // A stored level may be anything: at most one level deeper than the
      // open lists, and never past MAX_LIST_LEVEL, as the API validates.
      const requested = Number.isFinite(b.level) ? Math.trunc(b.level ?? 1) : 1;
      const level = Math.max(1, Math.min(requested, lists.length + 1, MAX_LIST_LEVEL));
      while (lists.length > level) closeList();
      if (lists.length === level && lists[level - 1] !== listTag) closeList();
      if (lists.length === level) out += "</li>";
      while (lists.length < level) {
        out += `<${listTag}>`;
        lists.push(listTag);
        if (lists.length < level) out += "<li>";
      }
      out += `${listItemOpen(b.itemKind)}${spans(b)}`;
      continue;
    }
    const tag = styles.get(b.style ?? "normal") ?? "p";
    out += `<${tag}>${spans(b)}</${tag}>`;
  }
  while (lists.length) closeList();
  return out;
}
