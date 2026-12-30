// The icon links every rendered page carries, however its theme wrote its head.

export type SiteIconHrefs = { icon: string; appleTouch: string };

const linkTag = /<link\b(?:[^>"']|"[^"]*"|'[^']*')*>/gi;
const linkRel = /\brel\s*=\s*(?:"([^"]*)"|'([^']*)'|([^ \t\n\f\r>]+))/i;
const headClose = /<\/head\s*>/i;

function attribute(value: string): string {
  return value.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");
}

function iconLinks(hrefs: SiteIconHrefs): string {
  return (
    `<link rel="icon" type="image/png" sizes="32x32" href="${attribute(hrefs.icon)}">` +
    `<link rel="apple-touch-icon" type="image/png" sizes="180x180" href="${attribute(hrefs.appleTouch)}">`
  );
}

// A theme's own icon links go only when the site icon replaces them. rel is
// read in quoted or unquoted form and in any attribute order.
export function htmlWithSiteIcon(page: string, hrefs: SiteIconHrefs): string {
  const close = headClose.exec(page);
  if (!close) return page;
  const without = page.replace(linkTag, (tag) => {
    const match = linkRel.exec(tag);
    if (!match) return tag;
    const rel = match[1] ?? match[2] ?? match[3] ?? "";
    return rel
      .toLowerCase()
      .split(/\s+/)
      .some((token) => token === "icon" || token === "apple-touch-icon")
      ? ""
      : tag;
  });
  const end = headClose.exec(without);
  if (!end) return without;
  return without.slice(0, end.index) + iconLinks(hrefs) + without.slice(end.index);
}
