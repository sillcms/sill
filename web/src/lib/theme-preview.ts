// A theme preview shows the site's own pages at /preview/TOKEN/site/PATH.

/** The site path a theme preview's address asks for; "" for one that is not a page. */
export function previewedPath(path: string): string {
  const page = path ? `/${path.replace(/^\/+|\/+$/g, "")}/` : "/";
  // The renderer answers these addresses itself, and none of them is a page.
  return /^\/(preview|theme|_[^/]*)\//.test(page) || /\.[a-z0-9]+\/$/i.test(page) ? "" : page;
}

/**
 * Keeps a visitor of the preview in it: links, forms and redirects to the site's
 * pages get the preview's address. Files keep theirs.
 */
export function previewHref(href: string, base: string): string {
  if (!href.startsWith("/") || href.startsWith("//")) return href;
  const [, path = "", rest = ""] = /^([^?#]*)(.*)$/.exec(href) ?? [];
  return path.endsWith("/") && previewedPath(path.slice(1)) ? `${base}${path.slice(1)}${rest}` : href;
}

export function previewLinks(html: string, base: string): string {
  return html.replace(/(<(?:a\b[^>]*?\shref|form\b[^>]*?\saction)=")([^"]*)(")/g, (_, before: string, href: string, after: string) => before + previewHref(href, base) + after);
}
