// Checks a static build: internal links, canonicals, hreflang, sitemaps and robots.txt.
// Usage: bun scripts/link-check.ts <site-dir> <site-url> [expected-pages...]
// Each expected-pages argument is a page path, or comma-separated paths of one translation group.
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative, sep } from "node:path";

export type Page = {
  path: string;
  links: string[];
  canonicals: string[];
  alternates: { lang: string; href: string }[];
  noindex: boolean;
};

export type Site = {
  // Site-relative file paths with a leading slash, e.g. "/about/index.html".
  files: Set<string>;
  pages: Map<string, Page>;
  redirects: Set<string>;
  read: (file: string) => string | undefined;
};

const decode = (value: string) =>
  value.replace(/&(amp|quot|#39|lt|gt);/g, (_, name) => ({ amp: "&", quot: '"', "#39": "'", lt: "<", gt: ">" })[name as string]!);

export async function parsePage(path: string, html: string): Promise<Page> {
  const page: Page = { path, links: [], canonicals: [], alternates: [], noindex: false };
  const rewriter = new HTMLRewriter()
    .on("a[href], area[href]", { element: (el) => void page.links.push(decode(el.getAttribute("href")!)) })
    .on("img[src], script[src], source[src], iframe[src]", { element: (el) => void page.links.push(decode(el.getAttribute("src")!)) })
    .on("link[href]", {
      element: (el) => {
        const href = decode(el.getAttribute("href")!);
        const rel = (el.getAttribute("rel") ?? "").toLowerCase().split(/\s+/);
        if (rel.includes("canonical")) page.canonicals.push(href);
        else if (rel.includes("alternate") && el.getAttribute("hreflang")) page.alternates.push({ lang: el.getAttribute("hreflang")!, href });
        else page.links.push(href);
      },
    })
    .on('meta[name="robots"]', {
      element: (el) => {
        if (/noindex/i.test(el.getAttribute("content") ?? "")) page.noindex = true;
      },
    });
  await rewriter.transform(new Response(html)).text();
  return page;
}

// The URL path a built HTML file is served at, or null for files that are not pages.
export function pagePath(file: string): string | null {
  if (file === "/404.html") return file;
  if (file.endsWith("/index.html")) return file.slice(0, -"index.html".length);
  return null;
}

// Paths on this site, or null for external links, fragments and other schemes.
export function internalPath(href: string, siteURL: URL, from: string): string | null {
  if (href.startsWith("#")) return null;
  try {
    const url = new URL(href, new URL(from, siteURL));
    return url.origin === siteURL.origin ? decodeURIComponent(url.pathname) : null;
  } catch {
    return null;
  }
}

// Why a site path would not be served as-is, or null when it resolves to a file.
export function resolveProblem(site: Site, path: string): string | null {
  if (site.redirects.has(path)) return "redirects";
  if (path.endsWith("/")) return site.files.has(`${path}index.html`) ? null : "404";
  if (site.files.has(path)) return null;
  if (site.files.has(`${path}/index.html`)) return "missing trailing slash";
  return "404";
}

const locs = (xml: string) => [...xml.matchAll(/<loc>\s*([^<]+?)\s*<\/loc>/g)].map((m) => decode(m[1]!));
const xhtmlLinks = (xml: string) => [...xml.matchAll(/<xhtml:link[^>]*\bhref="([^"]+)"/g)].map((m) => decode(m[1]!));
const urlBlocks = (xml: string) => [...xml.matchAll(/<url>([\s\S]*?)<\/url>/g)].map((m) => m[1]!);

// expected lists the pages the build must contain, grouped by translation.
export function check(site: Site, siteURL: URL, expected: string[][] = []): string[] {
  const problems: string[] = [];
  const at = (path: string) => new URL(path, siteURL).href;
  const target = (from: string, href: string, what: string) => {
    const path = internalPath(href, siteURL, from);
    if (path === null) return null;
    const problem = resolveProblem(site, path);
    if (problem) problems.push(`${from}: ${what} ${href} ${problem}`);
    return problem ? null : path;
  };

  if (site.pages.size === 0) problems.push("no pages were built");
  for (const path of expected.flat()) {
    if (!site.pages.has(path)) problems.push(`${path}: expected page was not built`);
  }
  // A page with a translation must carry hreflang; the sitemap alternates and the expected groups say which do.
  const translated = new Set(expected.filter((group) => group.length > 1).flat());
  for (const sitemap of [...site.files].filter((file) => /^\/sitemap.*\.xml$/.test(file) && file !== "/sitemap-index.xml")) {
    for (const block of urlBlocks(site.read(sitemap)!)) {
      const paths = [...locs(block), ...xhtmlLinks(block)].map((href) => internalPath(href, siteURL, sitemap));
      const distinct = new Set(paths.filter((path) => path !== null));
      if (distinct.size > 1) for (const path of distinct) translated.add(path);
    }
  }

  for (const page of site.pages.values()) {
    for (const href of page.links) target(page.path, href, "link");
    if (page.path === "/404.html") continue;

    if (page.canonicals.length !== 1) problems.push(`${page.path}: ${page.canonicals.length} canonical links, want 1`);
    else if (page.canonicals[0] !== at(page.path)) problems.push(`${page.path}: canonical ${page.canonicals[0]}, want ${at(page.path)}`);

    if (page.alternates.length === 0) {
      if (translated.has(page.path)) problems.push(`${page.path}: has translations but no hreflang links`);
      continue;
    }
    if (!page.alternates.some((alt) => alt.href === at(page.path) && alt.lang !== "x-default")) {
      problems.push(`${page.path}: hreflang links do not include the page itself`);
    }
    for (const alt of page.alternates) {
      if (!alt.href.startsWith(siteURL.origin + "/")) {
        problems.push(`${page.path}: hreflang ${alt.lang} ${alt.href} is not an absolute URL on ${siteURL.origin}`);
        continue;
      }
      const path = target(page.path, alt.href, `hreflang ${alt.lang}`);
      if (path === null || alt.lang === "x-default") continue;
      const other = site.pages.get(path);
      if (other && !other.alternates.some((back) => back.href === at(page.path))) {
        problems.push(`${page.path}: hreflang ${alt.lang} ${alt.href} does not link back`);
      }
    }
  }

  const robots = site.read("/robots.txt");
  const indexURL = at("/sitemap-index.xml");
  const sitemaps = new Set<string>();
  if (robots === undefined) problems.push("robots.txt is missing");
  else {
    const lines = [...robots.matchAll(/^sitemap:\s*(\S+)\s*$/gim)].map((m) => m[1]!);
    if (!lines.includes(indexURL)) problems.push(`robots.txt does not list Sitemap: ${indexURL}`);
    for (const href of lines) {
      const path = target("/robots.txt", href, "sitemap");
      if (path) sitemaps.add(path);
    }
  }
  const index = site.read("/sitemap-index.xml");
  if (index === undefined) problems.push("sitemap-index.xml is missing");
  else {
    for (const href of locs(index)) {
      const path = target("/sitemap-index.xml", href, "sitemap");
      if (path) sitemaps.add(path);
    }
  }

  const listed = new Set<string>();
  for (const sitemap of sitemaps) {
    if (sitemap === "/sitemap-index.xml") continue;
    const xml = site.read(sitemap) ?? "";
    for (const href of locs(xml)) {
      const path = target(sitemap, href, "url");
      if (path === null) continue;
      listed.add(path);
      const page = site.pages.get(path);
      if (page && page.canonicals[0] !== href) problems.push(`${sitemap}: ${href} has canonical ${page.canonicals[0] ?? "none"}`);
      if (page?.noindex) problems.push(`${sitemap}: ${href} is noindex`);
    }
    for (const href of xhtmlLinks(xml)) target(sitemap, href, "hreflang");
  }
  for (const page of site.pages.values()) {
    if (page.path !== "/404.html" && !page.noindex && !listed.has(page.path)) problems.push(`${page.path}: not in any sitemap`);
  }
  // Page order follows the file system, which differs between machines.
  return problems.sort();
}

function walk(dir: string, root: string, out: Set<string>) {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) walk(full, root, out);
    else out.add("/" + relative(root, full).split(sep).join("/"));
  }
}

export async function loadSite(dir: string): Promise<Site> {
  const files = new Set<string>();
  walk(dir, dir, files);
  const read = (file: string) => (files.has(file) ? readFileSync(join(dir, file), "utf8") : undefined);
  const pages = new Map<string, Page>();
  for (const file of files) {
    const path = pagePath(file);
    if (path) pages.set(path, await parsePage(path, read(file)!));
  }
  const redirects = new Set<string>();
  for (const line of (read("/_redirects") ?? "").split("\n")) {
    const source = line.trim().split(/\s+/)[0];
    if (source && !source.startsWith("#")) redirects.add(source);
  }
  return { files, pages, redirects, read };
}

if (import.meta.main) {
  const [dir, url] = process.argv.slice(2);
  if (!dir || !url || !existsSync(dir)) {
    console.error("usage: bun scripts/link-check.ts <site-dir> <site-url>");
    process.exit(2);
  }
  const site = await loadSite(dir);
  const problems = check(site, new URL(url), process.argv.slice(4).map((group) => group.split(",")));
  for (const problem of problems) console.error(problem);
  if (problems.length) {
    console.error(`link check: ${problems.length} problems`);
    process.exit(1);
  }
  console.log(`link check: ok (${site.pages.size} pages, ${site.files.size} files)`);
}
