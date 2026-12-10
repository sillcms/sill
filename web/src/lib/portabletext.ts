// Minimal Portable Text to HTML renderer. Escapes all text; links allow only
// http(s), mailto and site-relative URLs. Unknown block types render nothing
// and are reported, so a missing renderer is visible at build time.
import type { PTBlock, PTSpan } from "./cms";

const esc = (s: string) =>
  s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);

// Browsers read a backslash as a slash and drop tabs and newlines, so "/\\evil"
// or "/\t/evil" would leave the site.
const safeHref = (href = "") => (/^(https?:|mailto:|\/(?!\/))/i.test(href) && !/[\\\x00-\x1f\x7f]/.test(href) ? href : "#");

const decorators = new Map([["strong", "strong"], ["em", "em"], ["code", "code"], ["underline", "u"]]);
const styles = new Map([["normal", "p"], ["h2", "h2"], ["h3", "h3"], ["h4", "h4"], ["blockquote", "blockquote"]]);

export type PTImage = {
  src: string;
  alt: string;
  caption?: string | undefined;
  width: number;
  height: number;
  blurhash?: string | undefined;
  dominant_color?: string | undefined;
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
    ? { src: block.src, alt: block.alt ?? "", caption: block.caption, width: block.width!, height: block.height!, blurhash: block.blurhash, dominant_color: block.dominant_color }
    : null;
}

function spans(block: PTBlock): string {
  return (block.children ?? [])
    .map((span: PTSpan) => {
      let html = esc(span.text ?? "").replace(/\n/g, "<br>");
      for (const mark of span.marks ?? []) {
        const tag = decorators.get(mark);
        if (tag) {
          html = `<${tag}>${html}</${tag}>`;
          continue;
        }
        const def = block.markDefs?.find((d) => d._key === mark);
        if (def?._type === "link") html = `<a href="${esc(safeHref(def.href))}">${html}</a>`;
      }
      return html;
    })
    .join("");
}

export function toHTML(blocks: PTBlock[], onUnknown: (type: string) => void = () => {}): string {
  let out = "";
  let openList: string | null = null;
  for (const b of blocks) {
    const listTag = b.listItem === "number" ? "ol" : b.listItem === "bullet" ? "ul" : null;
    if (openList && openList !== listTag) {
      out += `</${openList}>`;
      openList = null;
    }
    if (b._type !== "block") {
      onUnknown(b._type);
      continue;
    }
    if (listTag) {
      if (!openList) out += `<${(openList = listTag)}>`;
      out += `<li>${spans(b)}</li>`;
      continue;
    }
    const tag = styles.get(b.style ?? "normal") ?? "p";
    out += `<${tag}>${spans(b)}</${tag}>`;
  }
  if (openList) out += `</${openList}>`;
  return out;
}
