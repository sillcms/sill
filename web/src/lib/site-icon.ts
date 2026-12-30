// The icon links every rendered page carries, however its theme wrote its head.

export type SiteIconHrefs = { icon: string; appleTouch: string };

type TagToken = {
  kind: "tag";
  name: string;
  closing: boolean;
  start: number;
  end: number;
  attributes: Map<string, string>;
};
type Token = TagToken | { kind: "comment"; start: number; end: number };

function space(char: string): boolean {
  return char === " " || char === "\t" || char === "\n" || char === "\f" || char === "\r";
}

function asciiLetter(char: string): boolean {
  const code = char.charCodeAt(0);
  return (code >= 65 && code <= 90) || (code >= 97 && code <= 122);
}

function tagNameChar(char: string): boolean {
  const code = char.charCodeAt(0);
  return asciiLetter(char) || (code >= 48 && code <= 57) || char === ":" || char === "-";
}

// readTag parses one tag without losing the text inside a quoted attribute.
function readTag(page: string, lower: string, start: number): TagToken | undefined {
  let i = start + 1;
  let closing = false;
  if (page.charAt(i) === "/") {
    closing = true;
    i++;
  }
  while (space(page.charAt(i))) i++;
  const nameStart = i;
  while (tagNameChar(page.charAt(i))) i++;
  if (i === nameStart) return undefined;
  const name = lower.slice(nameStart, i);
  const attributes = new Map<string, string>();
  let end = page.length;

  while (i < page.length) {
    while (space(page.charAt(i))) i++;
    if (page.charAt(i) === ">") {
      end = i + 1;
      break;
    }
    if (page.charAt(i) === "/") {
      i++;
      continue;
    }
    const attributeStart = i;
    while (i < page.length && !space(page.charAt(i)) && page.charAt(i) !== "=" && page.charAt(i) !== "/" && page.charAt(i) !== ">") i++;
    const attributeName = lower.slice(attributeStart, i);
    while (space(page.charAt(i))) i++;
    let value = "";
    if (page.charAt(i) === "=") {
      i++;
      while (space(page.charAt(i))) i++;
      const quote = page.charAt(i);
      if (quote === '"' || quote === "'") {
        i++;
        const valueStart = i;
        const closeQuote = page.indexOf(quote, i);
        if (closeQuote === -1) {
          value = page.slice(valueStart);
          i = page.length;
        } else {
          value = page.slice(valueStart, closeQuote);
          i = closeQuote + 1;
        }
      } else {
        const valueStart = i;
        while (i < page.length && !space(page.charAt(i)) && page.charAt(i) !== ">") i++;
        value = page.slice(valueStart, i);
      }
    }
    if (attributeName && !attributes.has(attributeName)) attributes.set(attributeName, value);
  }
  if (page.charAt(i) === ">") end = i + 1;
  return { kind: "tag", name, closing, start, end, attributes };
}

// htmlTokens names only the tags and comments, skipping both scripts and
// raw-text elements whose contents cannot be tags.
function htmlTokens(page: string): Token[] {
  const lower = page.toLowerCase();
  const tokens: Token[] = [];
  const rawTextTags = new Set(["script", "style", "title", "textarea"]);
  let rawText = "";
  let i = 0;
  while (i < page.length) {
    if (rawText) {
      const close = lower.indexOf(`</${rawText}`, i);
      if (close === -1) break;
      i = close;
      rawText = "";
    }
    if (lower.startsWith("<!--", i)) {
      const finish = page.indexOf("-->", i + 4);
      const end = finish === -1 ? page.length : finish + 3;
      tokens.push({ kind: "comment", start: i, end });
      i = end;
      continue;
    }
    if (page.charAt(i) === "<") {
      const nameStart = page.charAt(i + 1) === "/" ? i + 2 : i + 1;
      if (asciiLetter(page.charAt(nameStart))) {
        const tag = readTag(page, lower, i);
        if (tag) {
          tokens.push(tag);
          i = tag.end;
          if (!tag.closing && rawTextTags.has(tag.name)) rawText = tag.name;
          continue;
        }
      }
    }
    i++;
  }
  return tokens;
}

function attribute(value: string): string {
  return value.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");
}

function iconLinks(hrefs: SiteIconHrefs): string {
  return (
    `<link rel="icon" type="image/png" sizes="32x32" href="${attribute(hrefs.icon)}">` +
    `<link rel="apple-touch-icon" type="image/png" sizes="180x180" href="${attribute(hrefs.appleTouch)}">`
  );
}

function iconRel(value: string | undefined): boolean {
  return value !== undefined && value.toLowerCase().split(/[\t\n\f\r ]+/).some((token) => token === "icon" || token === "apple-touch-icon");
}

// A theme's own icon links go only when the site icon replaces them. rel is
// read in quoted or unquoted form and in any attribute order.
export function htmlWithSiteIcon(page: string, hrefs: SiteIconHrefs): string {
  const tokens = htmlTokens(page);
  const close = tokens.find((token) => token.kind === "tag" && token.closing && token.name === "head");
  if (!close) return page;
  const remove: TagToken[] = [];
  let inHead = false;
  for (const token of tokens) {
    if (token.start >= close.start) break;
    if (token.kind !== "tag") continue;
    if (token.name === "head") {
      if (!token.closing) inHead = true;
      continue;
    }
    if (inHead && token.name === "link" && !token.closing && iconRel(token.attributes.get("rel"))) remove.push(token);
  }
  let head = "";
  let copied = 0;
  for (const tag of remove) {
    head += page.slice(copied, tag.start);
    copied = tag.end;
  }
  head += page.slice(copied, close.start);
  return head + iconLinks(hrefs) + page.slice(close.start);
}
