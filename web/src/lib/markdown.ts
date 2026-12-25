// CommonMark representation of the CMS's Portable Text bodies. The output is
// deliberately plain enough for agents to parse without depending on HTML.
import type { ContentType, Entry, PTBlock, PTSpan } from "./cms";
import { displayFields } from "./entry-fields";
import { caveatWord } from "./portabletext";
import { textSpans } from "./pt-spans";
import { badgeOf, buttons, cardLinkLabel, columnBlocks, comparisonTable, comparisonWords, faqItems, href, installCommands, isObj, isSection, objects, sectionEmpty, sectionHidden, sectionLabel, text, type SectionButton } from "./sections";

// Browsers read a backslash as a slash and drop tabs and newlines, so "/\\evil"
// or "/\t/evil" would leave the site.
const safeHref = (href = "") => (/^(https?:|mailto:|\/(?!\/))/i.test(href) && !/[\\\x00-\x1f\x7f]/.test(href) ? href : "#");

export function markdownMirrorPath(entryPath: string): string {
  if (entryPath === "/") return "/index.md";
  // A page with slug "index" would share the home page's mirror.
  if (entryPath === "/index/" || !entryPath.endsWith("/")) return "";
  return `${entryPath.slice(0, -1)}.md`;
}

export function htmlPathForMirror(mirrorPath: string): string {
  if (mirrorPath === "/index.md") return "/";
  const base = mirrorPath.endsWith(".md") ? mirrorPath.slice(0, -3) : "";
  if (base === "" || base.endsWith("/")) return "";
  return `${base}/`;
}

// Escapes only what would change the meaning, so agents read plain prose:
// inline markup anywhere, block markers only where a line starts.
function escapeInlineWith(line: string, pattern: RegExp): string {
  return line
    .replace(pattern, "\\$1")
    .replace(/&(?=#?[A-Za-z0-9]+;)/g, "\\&")
    .replace(/!(?=\\\[)/g, "\\!");
}

function escapeInline(line: string): string {
  return escapeInlineWith(line, /([\\`*_[\]<>])/g);
}

function escapeTableInline(line: string): string {
  return escapeInlineWith(line, /([\\`*_[\]<>|])/g);
}

// The spaces are those of \s without the line ends, so no two lines read the
// same spaces and the time stays in line with the length of the text.
function escapeLineStart(text: string): string {
  return text
    .replace(/^([^\S\r\n\u2028\u2029]*)([#>+=~-])/gm, "$1\\$2")
    .replace(/^([^\S\r\n\u2028\u2029]*\d+)([.)])/gm, "$1\\$2");
}

const lineBreak = /\r\n|[\r\n]/g;

function linesOf(text: string): string[] {
  return text.replace(/\r\n/g, "\n").split(/[\r\n]/);
}

function escapeInlineText(text: string): string {
  return linesOf(text).map(escapeInline).join("\\\n");
}

function escapeText(text: string): string {
  return escapeLineStart(escapeInlineText(text));
}

function codeSpan(text: string): string {
  const runs = text.match(/`+/g) ?? [];
  const longest = runs.reduce((max, run) => Math.max(max, run.length), 0);
  const ticks = "`".repeat(longest + 1);
  const body = text.replace(lineBreak, " ");
  const padding = body.startsWith(" ") || body.endsWith(" ") || body.startsWith("`") || body.endsWith("`") ? " " : "";
  return `${ticks}${padding}${body}${padding}${ticks}`;
}

function destination(href: string): string {
  // Only what breaks a destination is encoded; existing %XX escapes stay as they are.
  const encoded = safeHref(href).replace(/[\s<>\x00-\x1f\x7f]/g, (char) => encodeURIComponent(char));
  return encoded.includes("(") || encoded.includes(")") ? `<${encoded}>` : encoded;
}

function inline(block: PTBlock): string {
  const spans = textSpans(block)
    .map((span: PTSpan) => {
      const marks = new Set(span.marks ?? []);
      let text = marks.has("code") ? codeSpan(span.text ?? "") : escapeInlineText(span.text ?? "");
      const start = text.length - text.trimStart().length;
      const core = text.trim();
      const lead = text.slice(0, start);
      const trail = text.slice(start + core.length);
      text = core;
      if (core && marks.has("strong")) text = `**${text}**`;
      if (core && marks.has("em")) text = `*${text}*`;
      if (marks.has("underline")) text = `<u>${text}</u>`;
      const linkKey = (span.marks ?? []).find((mark) =>
        block.markDefs?.some((def) => def._key === mark && def._type === "link"),
      );
      const link = block.markDefs?.find((def) => def._key === linkKey);
      if (link) text = `[${text}](${destination(link.href ?? "")})`;
      return lead + text + trail;
    });
  // Block markers are escaped on the joined text: spans like "1" and ". x"
  // only form a list marker together.
  const joined = spans
    .join("")
    // Leading indentation would turn a line into a code block.
    .replace(/^[ \t]+/gm, "");
  return escapeLineStart(joined);
}

function textBlock(block: PTBlock): string {
  const text = inline(block);
  const heading = new Map([["h2", "##"], ["h3", "###"], ["h4", "####"]]).get(block.style ?? "");
  if (heading) return `${heading} ${text}`;
  if (block.style === "blockquote") {
    return text.split("\n").map((line) => `> ${line}`).join("\n");
  }
  return text;
}

type ListNode = { block: PTBlock; children: ListNode[] };

function listForest(blocks: PTBlock[]): ListNode[] {
  const roots: ListNode[] = [];
  const stack: ListNode[] = [];
  for (const block of blocks) {
    const requested = Number.isFinite(block.level) ? Math.max(1, Math.floor(block.level ?? 1)) : 1;
    const depth = Math.min(requested, stack.length + 1);
    const node: ListNode = { block, children: [] };
    stack.length = Math.max(0, depth - 1);
    if (depth === 1) {
      roots.push(node);
    } else {
      stack[depth - 2]?.children.push(node);
    }
    stack[depth - 1] = node;
  }
  return roots;
}

function renderListNodes(nodes: ListNode[], indent: string): string[] {
  const lines: string[] = [];
  let index = 0;
  while (index < nodes.length) {
    const first = nodes[index];
    if (!first) break;
    const type = first.block.listItem;
    const group: ListNode[] = [];
    while (index < nodes.length) {
      const node = nodes[index];
      if (!node || node.block.listItem !== type) break;
      group.push(node);
      index += 1;
    }
    group.forEach((node, itemIndex) => {
      const marker = type === "number" ? `${itemIndex + 1}.` : "-";
      const kind = node.block.itemKind === "check" ? "✓ " : node.block.itemKind === "caveat" ? `${caveatWord}: ` : "";
      const content = `${kind}${inline(node.block)}`.split("\n");
      lines.push(`${indent}${marker} ${content[0] ?? ""}`);
      const childIndent = `${indent}${" ".repeat(marker.length + 1)}`;
      for (const line of content.slice(1)) lines.push(`${childIndent}${line}`);
      lines.push(...renderListNodes(node.children, childIndent));
    });
  }
  return lines;
}

function renderList(blocks: PTBlock[]): string {
  return renderListNodes(listForest(blocks), "").join("\n");
}

function codeBlock(block: PTBlock): string {
  const code = typeof block.code === "string"
    ? block.code
    : textSpans(block).map((span) => span.text ?? "").join("");
  const language = (block.language ?? "").replace(/[^\w+.#-]/g, "");
  const runs = code.match(/`+/g) ?? [];
  const longest = runs.reduce((max, run) => Math.max(max, run.length), 0);
  const fence = "`".repeat(Math.max(3, longest + 1));
  let end = code.length;
  while (code[end - 1] === "\n") end -= 1;
  return `${fence}${language}\n${code.slice(0, end)}\n${fence}`;
}

// Mirrors ValidImageSrc in api/internal/content/blocks.go. The public API makes
// stored paths absolute, so the site's own origin is accepted before the path.
// The path is checked as written, because parsing would resolve its "..".
function validImageSrc(src: string, site?: string | URL): boolean {
  const base = /^https?:\/\/[^/\\@?#\s]+/i.exec(src)?.[0] ?? "";
  if (base && !(site && URL.canParse(base) && new URL(base).origin === new URL(site).origin)) return false;
  const path = src.slice(base.length);
  return path.startsWith("/media/") && !/[?#%\\]/.test(path) && !path.split("/").some((segment) => segment === "." || segment === "..");
}

function imageBlock(block: PTBlock, site?: string | URL): string {
  const url = typeof block.src === "string" ? block.src : "";
  if (!validImageSrc(url, site)) return "";
  const alt = escapeText((block.alt ?? "").replace(lineBreak, " "));
  return `![${alt}](${destination(url)})`;
}

function link(label: string, target: string): string {
  const escaped = escapeInlineText(label.replace(lineBreak, " "));
  return target ? `[${escaped}](${destination(target)})` : escaped;
}

function buttonLinks(list: SectionButton[]): string {
  return list.map((button) => link(button.text, button.href)).join(" · ");
}

// A table cell on one line, its pipes escaped so they do not split the cell.
function tableCell(value: string): string {
  return escapeTableInline(value.replace(/\s+/g, " ").trim());
}

function comparisonMarkdown(block: PTBlock): string {
  const { columns, rows } = comparisonTable(block);
  if (rows.length === 0) return "";
  const line = (cells: string[]) => `| ${cells.join(" | ")} |`;
  const lines = [
    line(["", ...columns.map((column) => tableCell(column.heading))]),
    line(["---", ...columns.map(() => "---")]),
    ...rows.map((row) =>
      line([
        tableCell(row.note ? `${row.label} (${row.note})` : row.label),
        ...row.cells.map((cell) => tableCell(cell.value === "text" ? cell.text : comparisonWords[cell.value])),
      ]),
    ),
  ];
  return lines.join("\n");
}

function sectionImage(value: unknown, site?: string | URL): string {
  return isObj(value) ? imageBlock({ ...value, _type: "image" }, site) : "";
}

function badgeSuffix(item: { badge?: unknown }): string {
  const badge = badgeOf(item);
  return badge ? ` (${escapeInlineText(badge)})` : "";
}

// A section as plain Markdown, its parts in the order the page shows them.
function sectionMarkdown(block: PTBlock, site?: string | URL): string {
  const parts: string[] = [];
  const heading = (value: unknown, level = "##") => {
    const line = text(value).replace(/\s+/g, " ").trim();
    if (line) parts.push(`${level} ${escapeInlineText(line)}`);
  };
  const paragraph = (value: unknown) => {
    if (text(value).trim()) parts.push(escapeText(text(value).trim()));
  };
  paragraph(sectionLabel(block));
  switch (block._type) {
    case "sectionHero":
      heading(block.heading);
      paragraph(block.subheading);
      parts.push(buttonLinks(buttons(block)), sectionImage(block.image, site));
      break;
    case "sectionColumns":
      heading(block.heading);
      for (const column of objects(block.columns)) parts.push(portableTextMarkdown(columnBlocks(column), site).trimEnd());
      break;
    case "sectionCards":
      heading(block.heading);
      paragraph(block.intro);
      for (const card of objects(block.cards)) {
        const title = text(card.title).replace(/\s+/g, " ").trim();
        if (!title) continue;
        if (isObj(card.image) && card.image.decorative !== true) parts.push(sectionImage(card.image, site));
        const target = href(card.href);
        const label = cardLinkLabel(card);
        parts.push(`### ${link(title, label ? "" : target)}${badgeSuffix(card)}`);
        paragraph(card.text);
        if (label) parts.push(link(label, target));
      }
      parts.push(buttonLinks(buttons(block)));
      break;
    case "sectionCta":
      heading(block.heading);
      paragraph(block.text);
      parts.push(buttonLinks(buttons(block)));
      break;
    case "sectionFaq":
      heading(block.heading);
      paragraph(block.intro);
      for (const item of faqItems(block)) {
        parts.push(`### ${escapeInlineText(item.question.replace(/\s+/g, " "))}${badgeSuffix(item)}`);
        parts.push(portableTextMarkdown(item.answer).trimEnd());
      }
      parts.push(buttonLinks(buttons(block)));
      break;
    case "sectionQuote": {
      const quote = text(block.quote).trim();
      if (!quote) break;
      const by = [text(block.name).trim(), text(block.role).trim()].filter(Boolean).join(", ");
      const lines = escapeText(quote).split("\n");
      if (by) lines.push("", `— ${escapeInlineText(by.replace(lineBreak, " "))}`);
      parts.push(lines.map((line) => (line ? `> ${line}` : ">")).join("\n"));
      break;
    }
    case "sectionInstall":
      heading(block.heading);
      paragraph(block.intro);
      for (const item of installCommands(block)) {
        paragraph(item.label);
        parts.push(codeBlock({ _type: "code", code: item.command }));
      }
      break;
    case "sectionLogos": {
      heading(block.heading);
      const names = objects(block.logos).flatMap((logo) => {
        const name = text(logo.alt).replace(/\s+/g, " ").trim();
        return name ? [`- ${link(name, href(logo.href))}`] : [];
      });
      parts.push(names.join("\n"));
      break;
    }
    case "sectionComparison": {
      const table = comparisonMarkdown(block);
      if (!table) break;
      heading(block.heading);
      paragraph(block.intro);
      parts.push(table);
      break;
    }
  }
  return parts.filter(Boolean).join("\n\n");
}

function isListBlock(block: PTBlock): boolean {
  return block._type === "block" && (block.listItem === "bullet" || block.listItem === "number");
}

export function portableTextMarkdown(blocks: PTBlock[], site?: string | URL): string {
  const parts: string[] = [];
  let index = 0;
  while (index < blocks.length) {
    const block = blocks[index];
    if (!block) break;
    if (isListBlock(block)) {
      const list: PTBlock[] = [];
      while (index < blocks.length) {
        const item = blocks[index];
        if (!item || !isListBlock(item)) break;
        list.push(item);
        index += 1;
      }
      parts.push(renderList(list));
      continue;
    }
    index += 1;
    if (block._type === "block") {
      parts.push(textBlock(block));
    } else if (block._type === "code" || block._type === "codeBlock") {
      parts.push(codeBlock(block));
    } else if (block._type === "image") {
      parts.push(imageBlock(block, site));
    } else if (isSection(block) && !sectionHidden(block) && !sectionEmpty(block)) {
      parts.push(sectionMarkdown(block, site));
    }
  }
  const body = parts.filter(Boolean).join("\n\n").trimEnd();
  return body ? `${body}\n` : "";
}

export function entryMarkdown(entry: Entry, canonical: string, site: string | URL, typeDef?: ContentType | undefined): string {
  const fields: [string, string | undefined][] = [
    ["title", entry.title],
    ["description", entry.seo.description],
    ["lang", entry.lang],
    ["canonical", canonical],
    ["date", entry.published_at],
    ["updated", entry.updated_at],
  ];
  const yaml = fields
    .filter((pair): pair is [string, string] => typeof pair[1] === "string" && pair[1] !== "")
    .map(([key, value]) => `${key}: ${JSON.stringify(value)}`);
  const custom = displayFields(entry, typeDef, entry.lang)
    .map((field) => `- **${escapeInlineText(field.label)}:** ${escapeInlineText(field.text)}`)
    .join("\n");
  const body = [custom ? `## Fields\n\n${custom}` : "", portableTextMarkdown(entry.body, site).trimEnd()].filter(Boolean).join("\n\n");
  return `---\n${yaml.join("\n")}\n---\n\n${body}${body ? "\n" : ""}`;
}
