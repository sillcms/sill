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
 * the site get the preview's address, however they are written. Files, other
 * sites and links relative to the page keep theirs. site is the site's own address.
 */
export function previewHref(href: string, base: string, site: URL): string {
  if (!/^(https?:\/)?\//i.test(href) || !URL.canParse(href, site)) return href;
  const url = new URL(href, site);
  const page = url.host === site.host ? previewedPath(url.pathname) : "";
  return page ? `${base}${page.slice(1)}${url.search}${url.hash}` : href;
}

const entities: Record<string, string> = { "&amp;": "&", "&#38;": "&", "&quot;": '"', "&#34;": '"', "&#39;": "'", "&lt;": "<", "&gt;": ">" };

// Text in an attribute can hold any number of "<a", so a tag that has not ended
// stops at the next "<" instead of reading on to the end of the attribute.
export function previewLinks(html: string, base: string, site: URL): string {
  return html.replace(/(<(?:a\b(?:[^<>"]|"[^"]*")*?\shref|form\b(?:[^<>"]|"[^"]*")*?\saction)=")([^"]*)(")/g, (link, before: string, value: string, after: string) => {
    const href = value.replace(/&(?:amp|quot|lt|gt|#3[489]);/g, (entity) => entities[entity] ?? entity);
    const kept = previewHref(href, base, site);
    return kept === href ? link : before + kept.replace(/&/g, "&amp;").replace(/"/g, "&quot;") + after;
  });
}
