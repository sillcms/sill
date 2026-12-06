// Minimal Portable Text to HTML renderer. Escapes all text; links allow only
// http(s), mailto and site-relative URLs. Unknown block types render nothing
// and are reported, so a missing renderer is visible at build time.
import type { PTBlock, PTSpan } from "./cms";

const esc = (s: string) =>
  s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);

const safeHref = (href = "") => (/^(https?:|mailto:|\/(?!\/))/i.test(href) ? href : "#");

const decorators: Record<string, string> = { strong: "strong", em: "em", code: "code", underline: "u" };
const styles: Record<string, string> = { normal: "p", h2: "h2", h3: "h3", h4: "h4", blockquote: "blockquote" };

function spans(block: PTBlock): string {
  return (block.children ?? [])
    .map((span: PTSpan) => {
      let html = esc(span.text ?? "").replace(/\n/g, "<br>");
      for (const mark of span.marks ?? []) {
        const tag = decorators[mark];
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
    const tag = styles[b.style ?? "normal"] ?? "p";
    out += `<${tag}>${spans(b)}</${tag}>`;
  }
  if (openList) out += `</${openList}>`;
  return out;
}
