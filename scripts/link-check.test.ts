import { afterEach, describe, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { check, loadSite } from "./link-check";

const siteURL = new URL("https://site.test/");
const dirs: string[] = [];
afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

const page = (path: string, body: string, head = `<link rel="canonical" href="https://site.test${path}">`) =>
  `<!doctype html><html><head>${head}</head><body>${body}</body></html>`;
const pair = (self: string, other: string) =>
  `<link rel="canonical" href="https://site.test${self}">` +
  `<link rel="alternate" hreflang="en" href="https://site.test/">` +
  `<link rel="alternate" hreflang="de" href="https://site.test/de/">` +
  `<link rel="alternate" hreflang="x-default" href="https://site.test${self === "/" ? self : other}">`;

function goodSite(): Record<string, string> {
  return {
    "/index.html": page("/", `<a href="/about/">About</a><a href="/de/">de</a><img src="/hero.svg"><a href="https://other.test/x">x</a>`, pair("/", "/de/")),
    "/de/index.html": page("/de/", `<a href="/">en</a><a href="#top">top</a>`, pair("/de/", "/")),
    "/about/index.html": page("/about/", `<a href="/sitemap-en.xml">sitemap</a>`),
    "/404.html": page("/404.html", `<a href="/">home</a>`, ""),
    "/hero.svg": "<svg/>",
    "/_redirects": "# Managed by the CMS\n/old/ /about/ 301\n",
    "/robots.txt": "User-agent: *\nAllow: /\n\nSitemap: https://site.test/sitemap-index.xml\n",
    "/sitemap-index.xml": "<sitemapindex><sitemap><loc>https://site.test/sitemap-en.xml</loc></sitemap><sitemap><loc>https://site.test/sitemap-de.xml</loc></sitemap></sitemapindex>",
    "/sitemap-en.xml":
      '<urlset><url><loc>https://site.test/</loc><xhtml:link rel="alternate" hreflang="de" href="https://site.test/de/" /></url><url><loc>https://site.test/about/</loc></url></urlset>',
    "/sitemap-de.xml": "<urlset><url><loc>https://site.test/de/</loc></url></urlset>",
  };
}

async function problems(files: Record<string, string>, expected: string[][] = []) {
  const dir = mkdtempSync(join(tmpdir(), "link-check-"));
  dirs.push(dir);
  for (const [path, body] of Object.entries(files)) {
    mkdirSync(dirname(join(dir, path)), { recursive: true });
    writeFileSync(join(dir, path), body);
  }
  return check(await loadSite(dir), siteURL, expected);
}

describe("link check", () => {
  test("a consistent site passes", async () => {
    expect(await problems(goodSite())).toEqual([]);
  });

  test("reports a link without the trailing slash", async () => {
    const files = goodSite();
    files["/about/index.html"] = page("/about/", `<a href="/de">de</a>`);
    expect(await problems(files)).toEqual(["/about/: link /de missing trailing slash"]);
  });

  test("reports a link that 404s, also from the 404 page", async () => {
    const files = goodSite();
    files["/404.html"] = page("/404.html", `<a href="/gone/">gone</a>`, "");
    expect(await problems(files)).toEqual(["/404.html: link /gone/ 404"]);
  });

  test("reports a link to a redirect source", async () => {
    const files = goodSite();
    files["/about/index.html"] = page("/about/", `<a href="https://site.test/old/">old</a>`);
    expect(await problems(files)).toEqual(["/about/: link https://site.test/old/ redirects"]);
  });

  test("reports a wrong or missing canonical", async () => {
    const files = goodSite();
    files["/about/index.html"] = page("/about/", "", `<link rel="canonical" href="https://site.test/about">`);
    expect(await problems(files)).toEqual([
      "/about/: canonical https://site.test/about, want https://site.test/about/",
      "/sitemap-en.xml: https://site.test/about/ has canonical https://site.test/about",
    ]);
    files["/about/index.html"] = page("/about/", "", "");
    expect(await problems(files)).toContain("/about/: 0 canonical links, want 1");
  });

  test("reports hreflang that does not link back or misses the page itself", async () => {
    const files = goodSite();
    files["/de/index.html"] = page("/de/", "");
    expect(await problems(files)).toEqual([
      "/: hreflang de https://site.test/de/ does not link back",
      "/de/: has translations but no hreflang links",
    ]);
    files["/de/index.html"] = page("/de/", "", pair("/de/", "/").replace('hreflang="de" href="https://site.test/de/"', 'hreflang="de" href="https://site.test/about/"'));
    expect(await problems(files)).toContain("/de/: hreflang links do not include the page itself");
  });

  test("reports hreflang pointing at a missing page", async () => {
    const files = goodSite();
    files["/sitemap-de.xml"] = '<urlset><url><loc>https://site.test/de/</loc><xhtml:link rel="alternate" hreflang="en" href="https://site.test/en/" /></url></urlset>';
    expect(await problems(files)).toEqual(["/sitemap-de.xml: hreflang https://site.test/en/ 404"]);
  });

  test("reports sitemap gaps", async () => {
    const files = goodSite();
    files["/sitemap-en.xml"] = "<urlset><url><loc>https://site.test/</loc></url><url><loc>https://site.test/missing/</loc></url></urlset>";
    expect(await problems(files)).toEqual(["/about/: not in any sitemap", "/sitemap-en.xml: url https://site.test/missing/ 404"]);
  });

  test("a noindex page may stay out of the sitemap but must not be in it", async () => {
    const files = goodSite();
    files["/about/index.html"] = page("/about/", "", `<link rel="canonical" href="https://site.test/about/"><meta name="robots" content="noindex">`);
    expect(await problems(files)).toEqual(["/sitemap-en.xml: https://site.test/about/ is noindex"]);
  });

  test("reports robots.txt without the sitemap index, and a missing index", async () => {
    const files = goodSite();
    files["/robots.txt"] = "User-agent: *\nAllow: /\n";
    delete files["/sitemap-index.xml"];
    const found = await problems(files);
    expect(found).toContain("robots.txt does not list Sitemap: https://site.test/sitemap-index.xml");
    expect(found).toContain("sitemap-index.xml is missing");
    delete files["/robots.txt"];
    expect(await problems(files)).toContain("robots.txt is missing");
  });

  test("reports an empty build and seeded pages that are missing", async () => {
    expect(await problems({})).toContain("no pages were built");
    const files = goodSite();
    expect(await problems(files, [["/", "/de/"], ["/about/"]])).toEqual([]);
    expect(await problems(files, [["/contact/"]])).toEqual(["/contact/: expected page was not built"]);
  });

  test("reports a translated page that lost its hreflang links", async () => {
    const files = goodSite();
    files["/sitemap-de.xml"] = '<urlset><url><loc>https://site.test/de/</loc><xhtml:link rel="alternate" hreflang="en" href="https://site.test/" /></url></urlset>';
    files["/de/index.html"] = page("/de/", `<a href="/">en</a>`);
    expect(await problems(files)).toContain("/de/: has translations but no hreflang links");
    files["/index.html"] = page("/", `<a href="/about/">About</a><a href="/de/">de</a><img src="/hero.svg">`);
    files["/sitemap-en.xml"] = "<urlset><url><loc>https://site.test/</loc></url><url><loc>https://site.test/about/</loc></url></urlset>";
    files["/sitemap-de.xml"] = "<urlset><url><loc>https://site.test/de/</loc></url></urlset>";
    expect(await problems(files)).toEqual([]);
    expect(await problems(files, [["/", "/de/"]])).toEqual([
      "/: has translations but no hreflang links",
      "/de/: has translations but no hreflang links",
    ]);
  });

  test("reports problems in the same order whatever order the pages were read in", async () => {
    const files = goodSite();
    files["/de/index.html"] = page("/de/", "");
    const dir = mkdtempSync(join(tmpdir(), "link-check-"));
    dirs.push(dir);
    for (const [path, body] of Object.entries(files)) {
      mkdirSync(dirname(join(dir, path)), { recursive: true });
      writeFileSync(join(dir, path), body);
    }
    const site = await loadSite(dir);
    const reversed = { ...site, pages: new Map([...site.pages].reverse()) };
    expect(check(reversed, siteURL)).toEqual(check(site, siteURL));
  });
});
