// A theme preview shows the site's own pages at /preview/TOKEN/site/PATH.

/** The site path a theme preview's address asks for, as a URL spells it; "" for one that is not a page. */
export function previewedPath(path: string): string {
  // A URL reads a backslash as a slash and resolves dot segments, so the check
  // needs the path the renderer ends up with, not the one it was sent.
  const page = new URL(`http://site.invalid/${path}/`).pathname.replace(/\/{2,}/g, "/");
  // Only the site itself answers these addresses, and none of them is a page.
  return /^\/(preview\/[^/]|api\/public\/|_)/.test(page) || /\.[a-z0-9]+\/$/i.test(page) ? "" : page;
}

/**
 * Keeps a visitor of the preview in it: links, forms and redirects to a page of
 * the site get the preview's address, however they are written. Files and other
 * sites keep theirs. from is the address visitors have for the page.
 */
export function previewHref(href: string, base: string, from: URL): string {
  if (/^([#?]|$)/.test(href) || !URL.canParse(href, from)) return href;
  const url = new URL(href, from);
  if (url.host !== from.host || !/^https?:$/.test(url.protocol)) return href;
  const page = previewedPath(url.pathname);
  if (page) return `${base}${page.slice(1)}${url.search}${url.hash}`;
  // Relative to the preview's address, a file would be another one.
  return /^(https?:|[\\/])/i.test(href) ? href : url.href;
}

const entities: Record<string, string> = { "&amp;": "&", "&#38;": "&", "&quot;": '"', "&#34;": '"', "&#39;": "'", "&lt;": "<", "&gt;": ">" };

const tags = /<[a-z](?:[^>"']|"[^"]*"|'[^']*')*>/gi;
// The spaces are HTML's own: \s also has the non-breaking one, which is part of an
// address without quotes.
const target = /^(<(?:a[ \t\n\f\r](?:[^"']|"[^"]*"|'[^']*')*?(?<=[ \t\n\f\r"'])href|form[ \t\n\f\r](?:[^"']|"[^"]*"|'[^']*')*?(?<=[ \t\n\f\r"'])action)[ \t\n\f\r]*=[ \t\n\f\r]*)(?:"([^"]*)"|'([^']*)'|([^ \t\n\f\r"'>]+)(?=[ \t\n\f\r>]))/i;

// Text in an attribute can hold "<a href=" as it is. Every tag is therefore read
// to its end, so that such text is never taken for a link.
export function previewLinks(html: string, base: string, from: URL): string {
  return html.replace(tags, (tag) => tag.replace(target, (link, before: string, double?: string, single?: string, bare?: string) => {
    const value = double ?? single ?? bare ?? "";
    const href = value.replace(/&(?:amp|quot|lt|gt|#3[489]);/g, (entity) => entities[entity] ?? entity);
    const kept = previewHref(href, base, from);
    return kept === href ? link : `${before}"${kept.replace(/&/g, "&amp;").replace(/"/g, "&quot;")}"`;
  }));
}
