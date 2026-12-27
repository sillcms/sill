import { spawn } from "node:child_process";
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { join, relative, sep } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { modelWithTalk, textField } from "./content-model";
import { getThemeKey, themes } from "../src/themes/index";
import { startRenderer } from "./renderer-server";

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
const beaconURL = "https://cms.inline-guard.test/api/public/v1/not-found";

const languages = [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }];
const entries = [
  {
    id: "00000000-0000-4000-8000-000000000001",
    type: "page",
    slug: "home",
    lang: "en",
    translation_group: "00000000-0000-4000-8000-000000000011",
    title: "Fixture home",
    body: [
      {
        _type: "block",
        _key: "home",
        style: "normal",
        children: [{ _type: "span", text: "Fixture home body" }],
        markDefs: [],
      },
    ],
    seo: {},
    published_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    translations: [],
    terms: [],
  },
  {
    id: "00000000-0000-4000-8000-000000000002",
    type: "post",
    slug: "hello",
    lang: "en",
    translation_group: "00000000-0000-4000-8000-000000000012",
    title: "Fixture post",
    body: [
      {
        _type: "block",
        _key: "post",
        style: "normal",
        children: [{ _type: "span", text: "Fixture post body" }],
        markDefs: [],
      },
    ],
    seo: {},
    published_at: "2026-01-02T00:00:00Z",
    updated_at: "2026-01-02T00:00:00Z",
    translations: [],
    terms: [],
  },
  {
    id: "00000000-0000-4000-8000-000000000003",
    type: "page",
    slug: "sections",
    lang: "en",
    translation_group: "00000000-0000-4000-8000-000000000013",
    title: "Fixture sections",
    body: sectionsFixture(),
    seo: {},
    published_at: "2026-01-03T00:00:00Z",
    updated_at: "2026-01-03T00:00:00Z",
    translations: [],
    terms: [],
  },
  {
    id: "00000000-0000-4000-8000-000000000004",
    type: "event",
    slug: "launch",
    lang: "en",
    translation_group: "00000000-0000-4000-8000-000000000014",
    title: "Fixture launch",
    body: [
      {
        _type: "block",
        _key: "event",
        style: "normal",
        children: [{ _type: "span", text: "Fixture event body" }],
        markDefs: [],
      },
    ],
    fields: { venue: "Vitus", secret_note: "hidden field" },
    seo: {},
    published_at: "2026-01-04T00:00:00Z",
    updated_at: "2026-01-04T00:00:00Z",
    translations: [],
    terms: [],
  },
  {
    id: "00000000-0000-4000-8000-000000000005",
    type: "talk",
    slug: "keynote",
    lang: "en",
    translation_group: "00000000-0000-4000-8000-000000000015",
    title: "Fixture keynote",
    body: [],
    seo: {},
    published_at: "2026-01-05T00:00:00Z",
    updated_at: "2026-01-05T00:00:00Z",
    translations: [],
    terms: [],
  },
];
// One of each page section, with every setting a section takes, and a hidden
// one that must not reach the page.
function sectionsFixture() {
  const text = (value: string) => ({ _type: "block", style: "normal", markDefs: [], children: [{ _type: "span", text: value }] });
  return [
    { _type: "sectionHero", _key: "hero", heading: "Fixture hero", subheading: "Sub", buttons: [{ text: "Start", href: "/start/" }], image: { src: "/media/hero.svg", alt: "Hero image", width: 120, height: 60 }, alignment: "center", settings: { background: "dark", spacing: "large", width: "full", anchorId: "top" } },
    { _type: "sectionColumns", _key: "cols", columns: [{ blocks: [text("Column one"), { ...text("Call "), children: [{ _type: "span", text: "Call " }, { _type: "global", _key: "g1", key: "phone" }] }] }, { blocks: [text("Column two")] }, { blocks: [text("Column three")] }], settings: { width: "wide" } },
    { _type: "sectionCards", _key: "cards", heading: "Cards", cards: [{ title: "Card one", text: "One", href: "/one/", image: { src: "/media/card.svg", alt: "Card image", width: 120, height: 80 } }, { title: "Card two" }], settings: { background: "muted", anchorId: "top" } },
    { _type: "sectionCta", _key: "cta", heading: "Fixture call", text: "Act now", button: { text: "Go", href: "/go/" }, style: "accent" },
    { _type: "sectionFaq", _key: "faq", heading: "Questions", items: [{ question: "Fixture question?", answer: [text("Fixture answer.")] }], settings: { spacing: "small" } },
    { _type: "sectionQuote", _key: "quote", quote: "Fixture quote", name: "Ada", role: "Engineer", settings: { width: "narrow" } },
    { _type: "sectionInstall", _key: "install", heading: "Install", intro: "One step.", commands: [{ label: "Docker", command: "docker compose up" }, { command: "go install ./cmd/sill" }] },
    { _type: "sectionLogos", _key: "logos", heading: "Logos", logos: [{ src: "/media/logo.svg", alt: "Logo", width: 120, height: 40 }] },
    {
      _type: "sectionComparison",
      _key: "compare",
      heading: "Fixture comparison",
      columns: [{ heading: "Sill", highlighted: true }, { heading: "Other" }, { heading: "Third" }],
      rows: [
        { label: "Row one", cells: [{ value: "yes" }, { value: "no" }, { value: "partial" }] },
        { label: "Row two", cells: [{ value: "text", text: "Free" }, { value: "yes" }, { value: "no" }] },
        { label: "Row three", note: "A note", cells: [{ value: "yes" }, { value: "yes" }, { value: "no" }] },
        { label: "Row four", cells: [{ value: "no" }, { value: "partial" }, { value: "yes" }] },
      ],
    },
    { _type: "sectionComparison", _key: "compare-off", heading: "Hidden comparison", columns: [{ heading: "A" }, { heading: "B" }], rows: [{ label: "R", cells: [{ value: "yes" }, { value: "no" }] }], settings: { hidden: true } },
    { _type: "sectionCta", _key: "off", heading: "Hidden fixture", button: { text: "No", href: "/no/" }, settings: { hidden: true } },
  ];
}

const settings: {
  analytics: { provider: string; site_id: string } | null;
  languages: Record<string, { site_name: string; home: { type: string; slug: string } }>;
} = {
  analytics: { provider: "plausible", site_id: "example.com" },
  languages: {
    en: { site_name: "Fixture", home: { type: "page", slug: "home" } },
  },
};

function json(res: import("node:http").ServerResponse, data: unknown, status = 200) {
  res.writeHead(status, { "content-type": "application/json" }).end(JSON.stringify(data));
}

function mockCMS(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://cms.test");
    const path = url.pathname;
    if (path.startsWith("/media/")) {
      res.writeHead(200, { "content-type": "image/svg+xml" });
      return res.end(req.method === "HEAD" ? undefined : "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"120\" height=\"80\"/>");
    }
    if (path === `${apiPrefix}/languages`) return json(res, { data: languages });
    if (path === `${apiPrefix}/content-model`) {
      const venue = { ...textField("venue", "Venue"), required: true };
      const secret = { ...textField("secret_note", "Secret note"), admin_only: true };
      return json(res, { data: modelWithTalk([venue, secret]) });
    }
    if (path === `${apiPrefix}/settings`) return json(res, { data: settings });
    if (path === `${apiPrefix}/entries`) {
      const type = url.searchParams.get("type") ?? "";
      const lang = url.searchParams.get("lang") ?? "";
      const data = entries.filter((entry) => (!type || entry.type === type) && (!lang || entry.lang === lang));
      return json(res, { data, next_cursor: null, counts: { en: data.filter((entry) => entry.type === "post").length } });
    }
    if (path.startsWith(`${apiPrefix}/entries/`)) {
      const [type, lang, slug] = path.slice(`${apiPrefix}/entries/`.length).split("/").map(decodeURIComponent);
      const entry = entries.find((candidate) => candidate.type === type && candidate.lang === lang && candidate.slug === slug);
      return entry ? json(res, { data: entry }) : json(res, { error: "not found" }, 404);
    }
    if (path.startsWith(`${apiPrefix}/comments/`)) return json(res, { data: [], more: false });
    if (path === `${apiPrefix}/terms`) return json(res, { data: [], next_cursor: null });
    if (path === `${apiPrefix}/globals/en`) return json(res, { data: { phone: "555 0100" } });
    if (path.startsWith(`${apiPrefix}/menus/`)) return json(res, { error: "not found" }, 404);
    if (path === `${apiPrefix}/redirects`) return json(res, { data: [] });
    if (path === `${apiPrefix}/preview` && req.method === "POST") {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        const { token } = JSON.parse(body) as { token: string };
        if (token === "pv_draft" || token === "lp_draft") return json(res, { data: { ...entries[0], title: "Fixture draft" } });
        if (token === "pv_sections" || token === "lp_sections") return json(res, { data: entries.find((entry) => entry.slug === "sections") });
        if (token === "lp_signedout") return json(res, { error: "sign in" }, 401);
        if (token === "pv_expired") return json(res, { error: "gone" }, 410);
        return json(res, { error: "not found" }, 404);
      });
      return;
    }
    return json(res, { error: "not found" }, 404);
  });
}

function walkFiles(dir: string, suffix: string): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) out.push(...walkFiles(full, suffix));
    else if (full.endsWith(suffix)) out.push(full);
  }
  return out;
}

function astroSources(): string[] {
  return walkFiles(join(webRoot, "src"), ".astro");
}

// tagAttributes parses one tag's attributes, so the script scan reads the real
// src and not a look-alike attribute such as data-src. Quotes are optional in
// HTML, and a missing value means the empty string.
export function tagAttributes(tag: string): Map<string, string> {
  const attributes = new Map<string, string>();
  const tagName = /^<\s*[a-zA-Z][^\s/>]*/.exec(tag);
  if (!tagName) return attributes;
  let i = tagName[0].length;
  while (i < tag.length) {
    while (i < tag.length && /\s/.test(tag.charAt(i))) i++;
    if (i >= tag.length || tag.charAt(i) === ">" || tag.startsWith("/>", i)) break;
    const name = /^[^\s=/>]+/.exec(tag.slice(i));
    if (!name) break;
    i += name[0].length;
    while (i < tag.length && /\s/.test(tag.charAt(i))) i++;
    let value = "";
    if (tag.charAt(i) === "=") {
      i++;
      while (i < tag.length && /\s/.test(tag.charAt(i))) i++;
      const quote = tag.charAt(i);
      if (quote === '"' || quote === "'") {
        const end = tag.indexOf(quote, i + 1);
        value = end === -1 ? tag.slice(i + 1) : tag.slice(i + 1, end);
        i = end === -1 ? tag.length : end + 1;
      } else {
        const unquoted = /^[^\s>]*/.exec(tag.slice(i));
        value = unquoted ? unquoted[0] : "";
        i += value.length;
      }
    }
    attributes.set(name[0].toLowerCase(), value);
  }
  return attributes;
}

// scriptTags reads opening script tags without letting a > inside a quoted
// attribute end the tag early.
function scriptTags(html: string): string[] {
  const tags: string[] = [];
  const starts = /<script\b/gi;
  for (let start = starts.exec(html); start !== null; start = starts.exec(html)) {
    let end = -1;
    let quote = "";
    for (let i = start.index + start[0].length; i < html.length; i++) {
      const char = html.charAt(i);
      if (quote) {
        if (char === quote) quote = "";
      } else if (char === '"' || char === "'") {
        quote = char;
      } else if (char === ">") {
        end = i;
        break;
      }
    }
    if (end === -1) break;
    tags.push(html.slice(start.index, end + 1));
    starts.lastIndex = end + 1;
  }
  return tags;
}

// externalScriptOrigins lists the origins of <script src> tags that load from
// another origin; a host CSP's script-src must allow each of them.
export function externalScriptOrigins(html: string): string[] {
  const fixtureOrigin = "http://fixture.invalid";
  const origins: string[] = [];
  for (const tag of scriptTags(html)) {
    const src = tagAttributes(tag).get("src");
    if (!src) continue;
    // Resolving against a fixture origin catches protocol-relative src values.
    const origin = new URL(src, fixtureOrigin).origin;
    if (origin !== fixtureOrigin) origins.push(origin);
  }
  return origins;
}

// Plausible marks its script with data-domain, which still identifies it when
// a proxy serves the script from the site's own origin.
function analyticsScriptTags(html: string): string[] {
  const tags: string[] = [];
  for (const tag of scriptTags(html)) {
    const attributes = tagAttributes(tag);
    const type = attributes.get("type")?.trim().toLowerCase();
    if (type !== "application/ld+json" && attributes.has("data-domain") && attributes.has("src")) tags.push(tag);
  }
  return tags;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function jsonLdGraphs(html: string): Record<string, unknown>[] {
  const graphs: Record<string, unknown>[] = [];
  for (const match of html.matchAll(/<script\b[^>]*\btype=(["'])application\/ld\+json\1[^>]*>([\s\S]*?)<\/script>/gi)) {
    const source = match[2];
    if (!source) continue;
    const parsed: unknown = JSON.parse(source);
    if (isRecord(parsed)) graphs.push(parsed);
  }
  return graphs;
}

function sectionFragment(html: string, className: string): string {
  const start = html.indexOf(className);
  if (start < 0) return "";
  const end = html.indexOf("</section>", start);
  return html.slice(start, end < 0 ? undefined : end);
}

export function inlineHTMLProblems(html: string, label: string): string[] {
  const problems: string[] = [];
  problems.push(...Array.from(html.matchAll(/<style\b[^>]*>/gi), () => `${label}: <style> element`));
  for (const tag of scriptTags(html)) {
    const attributes = tagAttributes(tag);
    const type = attributes.get("type")?.trim().toLowerCase();
    if (!attributes.get("src") && type !== "application/ld+json") {
      problems.push(`${label}: <script> without src`);
    }
  }
  for (const match of html.matchAll(/<[a-z][^>]*>/gi)) {
    const tag = match[0];
    if (/\sstyle\s*=/i.test(tag)) problems.push(`${label}: style attribute in ${tag.slice(0, 80)}`);
    const handler = /\son[a-z]+\s*=/i.exec(tag);
    if (handler) problems.push(`${label}: inline event handler ${handler[0].trim()} in ${tag.slice(0, 80)}`);
  }
  return problems;
}

function sourceProblems(): string[] {
  const problems: string[] = [];
  for (const file of astroSources()) {
    const source = readFileSync(file, "utf8");
    const label = relative(webRoot, file).split(sep).join("/");
    if (source.includes("is:inline")) problems.push(`${label}: is:inline`);
    if (/<style[\s>]/i.test(source)) problems.push(`${label}: <style element`);
    if (/\sstyle\s*=/i.test(source)) problems.push(`${label}: style attribute`);
  }
  return problems;
}

async function build(output: "server" | "static", outDir: string, apiURL: string, theme: string): Promise<void> {
  const child = spawn("bun", ["run", "build"], {
    cwd: webRoot,
    env: {
      ...process.env,
      OUTPUT: output,
      ASTRO_OUT_DIR: outDir,
      ASTRO_TELEMETRY_DISABLED: "1",
      CMS_API_URL: apiURL,
      CMS_MEDIA_URL: apiURL,
      SITE_URL: "https://inline-guard.test/",
      SITE_THEME: theme,
      NOT_FOUND_BEACON_URL: beaconURL,
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let stdout = "";
  let stderr = "";
  child.stdout.on("data", (chunk) => (stdout += chunk));
  child.stderr.on("data", (chunk) => (stderr += chunk));
  const status = await new Promise<number | null>((resolve) => child.on("close", resolve));
  if (status !== 0) {
    throw new Error(`${output} build failed for ${theme}\n${stdout}\n${stderr}`);
  }
}

let api: Server;
let apiURL = "";
let work = "";

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".inline-guard-"));
  api = mockCMS();
  await new Promise<void>((resolve) => api.listen(0, "127.0.0.1", resolve));
  const address = api.address();
  if (!address || typeof address === "string") throw new Error("mock CMS did not bind");
  apiURL = `http://127.0.0.1:${address.port}`;
});

afterAll(async () => {
  await new Promise<void>((resolve) => api.close(() => resolve()));
  rmSync(work, { recursive: true, force: true });
});

test("externalScriptOrigins reads the real src attribute", () => {
  expect(externalScriptOrigins('<script src="/app.js" data-src="//cdn.example/app.js"></script>')).toEqual([]);
  expect(externalScriptOrigins('<script data-src="/app.js" src="//cdn.example/app.js"></script>')).toEqual(["http://cdn.example"]);
  expect(externalScriptOrigins("<script src='https://plausible.io/js/script.js'></script>")).toEqual(["https://plausible.io"]);
  expect(externalScriptOrigins("<script src=https://plausible.io/js/script.js></script>")).toEqual(["https://plausible.io"]);
  expect(externalScriptOrigins('<script data-label="a > b" src="https://plausible.io/js/script.js"></script>')).toEqual(["https://plausible.io"]);
  expect(inlineHTMLProblems('<script data-src="/app.js">alert(1)</script>', "page")).toEqual(["page: <script> without src"]);
});

test("analyticsScriptTags identifies the analytics script in any attribute order", () => {
  expect(analyticsScriptTags('<script src="/js/script.js" defer data-domain="example.com"></script>')).toHaveLength(1);
  expect(analyticsScriptTags('<script data-domain="example.com" src="https://plausible.io/js/script.js" defer></script>')).toHaveLength(1);
  expect(analyticsScriptTags('<script type="module" src="/_astro/site.js"></script>')).toHaveLength(0);
  expect(analyticsScriptTags('<script type="application/ld+json">{"@type":"WebSite"}</script>')).toHaveLength(0);
});

test("Astro sources do not author inline JavaScript or CSS", () => {
  expect(sourceProblems()).toEqual([]);
});

function themesToCheck(): string[] {
  const configured = process.env.SITE_THEME;
  if (configured) return [getThemeKey(configured)];
  return Object.keys(themes).sort();
}

// A mounted theme may use PortableText only as a fallback, so the fixture's
// leading hero decides whether its sections use Sill's renderer.
function usesDefaultSectionRenderer(theme: string, sectionsPage: string): boolean {
  if (theme === "business" || theme === "starter" || theme === "twentytwentyfive") return true;
  return sectionsPage.includes("cms-section-hero");
}

test("default-rendering assertions follow the renderer in use", () => {
  for (const theme of ["business", "starter", "twentytwentyfive"]) expect(usesDefaultSectionRenderer(theme, "")).toBe(true);
  expect(usesDefaultSectionRenderer("sill-site", '<section class="cms-section-hero">')).toBe(true);
  expect(usesDefaultSectionRenderer("sill-site", '<section class="sill-hero">')).toBe(false);
});

test("server-rendered and statically built pages contain no inline JavaScript or CSS", async () => {
  for (const theme of themesToCheck()) {
    const serverOut = join(work, `server-${theme}`);
    const staticOut = join(work, `static-${theme}`);
    await build("server", serverOut, apiURL, theme);
    await build("static", staticOut, apiURL, theme);

    const started = await startRenderer(join(serverOut, "server", "entry.mjs"), {
      cwd: webRoot,
      env: {
        ...process.env,
        CMS_API_URL: apiURL,
        SITE_URL: "https://inline-guard.test/",
        SITE_THEME: theme,
      },
    });
    const { port } = started;
    const renderer = started.child;
    let serverHTML = "";
    let serverNotFoundHTML = "";
    let serverSectionsHTML = "";
    let eventHTML = "";
    let eventArchiveHTML = "";
    let eventMarkdown = "";
    let blogHTML = "";
    const eventListings: Record<string, string> = {};
    let speculationRules: string | null = null;
    const previews: { token: string; status: number; cacheControl: string | null; html: string }[] = [];
    const sections: { path: string; status: number; cacheControl: string | null; allowOrigin: string | null; html: string }[] = [];
    const samples: { path: string; status: number; cacheControl: string | null; html: string }[] = [];
    try {
      const response = await fetch(`http://127.0.0.1:${port}/`);
      serverHTML = await response.text();
      speculationRules = response.headers.get("speculation-rules");
      serverNotFoundHTML = await (await fetch(`http://127.0.0.1:${port}/no-such-page/`)).text();
      serverSectionsHTML = await (await fetch(`http://127.0.0.1:${port}/sections/`)).text();
      const eventResponse = await fetch(`http://127.0.0.1:${port}/events/launch/`);
      eventHTML = await eventResponse.text();
      eventArchiveHTML = await (await fetch(`http://127.0.0.1:${port}/events/`)).text();
      eventMarkdown = await (await fetch(`http://127.0.0.1:${port}/events/launch.md`)).text();
      blogHTML = await (await fetch(`http://127.0.0.1:${port}/blog/`)).text();
      for (const path of ["sitemap-en.xml", "rss-en.xml", "llms.txt", "llms-full.txt", "sitemap.md"]) {
        eventListings[path] = await (await fetch(`http://127.0.0.1:${port}/${path}`)).text();
      }
      for (const token of ["pv_draft", "pv_expired", "pv_unknown", "lp_draft", "lp_signedout", "pv_sections", "lp_sections"]) {
        const preview = await fetch(`http://127.0.0.1:${port}/preview/${token}/`);
        previews.push({
          token,
          status: preview.status,
          cacheControl: preview.headers.get("cache-control"),
          html: await preview.text(),
        });
      }
      // One section of a live preview's draft, as the sandboxed frame (origin "null") asks for it.
      for (const path of ["lp_sections/section/hero", "lp_sections/section/cards", "lp_sections/section/cols", "lp_sections/section/nope", "pv_sections/section/hero", "lp_signedout/section/hero"]) {
        const section = await fetch(`http://127.0.0.1:${port}/preview/${path}/`, { headers: { origin: "null" } });
        sections.push({ path, status: section.status, cacheControl: section.headers.get("cache-control"), allowOrigin: section.headers.get("access-control-allow-origin"), html: await section.text() });
      }
      // A section request from another origin gets no cross-origin read.
      const crossOrigin = await fetch(`http://127.0.0.1:${port}/preview/lp_sections/section/hero/`, { headers: { origin: "https://other.example" } });
      sections.push({ path: "lp_sections/section/hero from another origin", status: crossOrigin.status, cacheControl: crossOrigin.headers.get("cache-control"), allowOrigin: crossOrigin.headers.get("access-control-allow-origin"), html: await crossOrigin.text() });
      // The section picker's samples (#785), drawn by the theme for a live preview token only.
      for (const path of ["lp_sections/sample/sectionHero/_default", "lp_sections/sample/sectionHero/nope", "lp_sections/sample/sectionNope/_default", "pv_sections/sample/sectionHero/_default", "lp_signedout/sample/sectionHero/_default", "lp_sections/sample/_draft/hero", "lp_sections/sample/_draft/nope", "pv_sections/sample/_draft/hero", "lp_signedout/sample/_draft/hero"]) {
        const sample = await fetch(`http://127.0.0.1:${port}/preview/${path}/`);
        samples.push({ path, status: sample.status, cacheControl: sample.headers.get("cache-control"), html: await sample.text() });
      }
    } finally {
      renderer.kill();
    }

    const sample = samples[0]?.html ?? "";
    const thumb = samples.find(({ path }) => path === "lp_sections/sample/_draft/hero")?.html ?? "";
    const swapped = sections[0]?.html ?? "";
    const sectionsPage = readFileSync(join(staticOut, "sections", "index.html"), "utf8");
    const defaultSections = usesDefaultSectionRenderer(theme, sectionsPage);
    // Preview status, cache-control, CORS and draft-mark isolation come from the
    // preview shell, and the sample and redraw endpoints draw with Sill's own
    // renderer, so they hold for every theme; only the assertions in the
    // defaultSections blocks may follow the renderer the theme uses for the page.
    expect(sections.map(({ path, status, cacheControl, allowOrigin }) => [path, status, cacheControl, allowOrigin])).toEqual([
      ["lp_sections/section/hero", 200, "private, no-store", "null"],
      ["lp_sections/section/cards", 200, "private, no-store", "null"],
      ["lp_sections/section/cols", 200, "private, no-store", "null"],
      ["lp_sections/section/nope", 404, "private, no-store", "null"],
      ["pv_sections/section/hero", 404, "private, no-store", "null"],
      ["lp_signedout/section/hero", 401, "private, no-store", "null"],
      ["lp_sections/section/hero from another origin", 200, "private, no-store", null],
    ]);
    expect(samples.map(({ path, status, cacheControl }) => [path, status, cacheControl])).toEqual([
      ["lp_sections/sample/sectionHero/_default", 200, "private, no-store"],
      ["lp_sections/sample/sectionHero/nope", 404, "private, no-store"],
      ["lp_sections/sample/sectionNope/_default", 404, "private, no-store"],
      ["pv_sections/sample/sectionHero/_default", 404, "private, no-store"],
      ["lp_signedout/sample/sectionHero/_default", 401, "private, no-store"],
      ["lp_sections/sample/_draft/hero", 200, "private, no-store"],
      ["lp_sections/sample/_draft/nope", 404, "private, no-store"],
      ["pv_sections/sample/_draft/hero", 404, "private, no-store"],
      ["lp_signedout/sample/_draft/hero", 401, "private, no-store"],
    ]);
    expect(sample).toContain('id="sill-sample"');
    expect(sample).toContain("A clear headline");
    expect(sample).not.toContain("data-sill-section");
    // A collapsed card's thumbnail (#795): the draft's own section, without marks or the edit layer.
    expect(thumb).toContain('id="sill-sample"');
    expect(thumb).toContain("Fixture hero");
    expect(thumb).not.toContain("Fixture question?");
    expect(thumb).not.toContain("data-sill-");
    expect(thumb).not.toContain("live-edit");
    expect(swapped).toContain('data-sill-section="hero"');
    expect(swapped).toContain('data-sill-field="heading"');
    expect(swapped).not.toContain('data-sill-section="cards"');
    expect(swapped).not.toContain("live-edit");
    const duplicateAnchor = sections.find(({ path }) => path === "lp_sections/section/cards")?.html ?? "";
    expect(duplicateAnchor).not.toContain('id="top"');
    expect(sections.find(({ path }) => path === "lp_sections/section/cols")?.html).toContain("Call 555 0100");

    expect(previews.map(({ token, status, cacheControl }) => [token, status, cacheControl])).toEqual([
      ["pv_draft", 200, "private, no-store"],
      ["pv_expired", 410, "private, no-store"],
      ["pv_unknown", 404, "private, no-store"],
      ["lp_draft", 200, "private, no-store"],
      ["lp_signedout", 401, "private, no-store"],
      ["pv_sections", 200, "private, no-store"],
      ["lp_sections", 200, "private, no-store"],
    ]);
    expect(previews[0]?.html).toContain("Fixture draft");
    expect(previews[0]?.html).not.toContain("/live-preview.js");
    expect(previews[1]?.html).toContain("This preview link has expired");
    expect(previews[3]?.html).toContain("Fixture draft");
    expect(previews[3]?.html).not.toContain("/live-preview.js");
    expect(previews[4]?.html).toContain("Sign in to see this preview");
    expect(previews[4]?.html).not.toContain("Fixture draft");
    const marked = [["server /", serverHTML], ["server /sections/", serverSectionsHTML], ["server 404", serverNotFoundHTML], ...previews.filter((preview) => !preview.token.startsWith("lp_")).map((preview) => [`${theme} server /preview/${preview.token}/`, preview.html])];
    for (const file of walkFiles(staticOut, ".html")) marked.push([`static ${relative(staticOut, file)}`, readFileSync(file, "utf8")]);
    expect(marked.filter(([, html]) => html?.includes("data-sill-")).map(([label]) => label)).toEqual([]);

    if (defaultSections) {
      // Only a live preview carries the marks its edit layer reads.
      const livePage = previews[6]?.html ?? "";
      for (const key of ["hero", "cols", "cards", "cta", "faq", "quote", "install", "logos", "compare"]) expect(livePage).toContain(`data-sill-section="${key}"`);
      expect(livePage).toContain('data-sill-field="heading"');
      expect(serverSectionsHTML).toContain("Fixture hero");
      expect(livePage).toContain("Call 555 0100");
      expect(previews[5]?.html).toContain("Fixture hero");
      expect(sectionsPage.match(/id="top"/g)).toHaveLength(1);
    }

    expect(eventHTML).toContain("Fixture launch");
    expect(eventHTML).toContain("Venue");
    expect(eventHTML).toContain("Vitus");
    expect(eventHTML).not.toContain("hidden field");
    expect(eventArchiveHTML).toContain("Fixture launch");
    expect(eventArchiveHTML).toContain('href="/events/launch/"');
    expect(eventMarkdown).toContain("- **Venue:** Vitus");
    expect(eventMarkdown).not.toContain("hidden field");
    const staticEvent = readFileSync(join(staticOut, "events", "launch", "index.html"), "utf8");
    expect(staticEvent).toContain("Vitus");
    expect(staticEvent).not.toContain("hidden field");
    expect(readFileSync(join(staticOut, "events", "index.html"), "utf8")).toContain('href="/events/launch/"');
    expect(readFileSync(join(staticOut, "events", "launch.md"), "utf8")).toContain("- **Venue:** Vitus");
    expect(eventArchiveHTML).toContain("<title>Events</title>");
    expect(eventArchiveHTML).toContain(">Events</h1>");
    expect(blogHTML).toContain('<title lang="en">Blog</title>');
    expect(blogHTML).toContain(">Blog</h1>");
    // Server and static output list the event, and never the talk, which has no page, or the admin-only value.
    for (const [path, text] of Object.entries(eventListings)) {
      for (const output of [text, readFileSync(join(staticOut, path), "utf8")]) {
        expect(output, path).toContain("https://inline-guard.test/events/launch");
        expect(output, path).not.toContain("keynote");
      }
      expect(text, path).not.toContain("hidden field");
    }
    for (const suffix of [".html", ".md", ".txt", ".xml", ".json"]) {
      for (const file of walkFiles(staticOut, suffix)) {
        const text = readFileSync(file, "utf8");
        expect(text, file).not.toContain("hidden field");
        expect(text, file).not.toContain("keynote");
      }
    }

    const problems = inlineHTMLProblems(serverHTML, `${theme} server /`);
    problems.push(...inlineHTMLProblems(serverNotFoundHTML, `${theme} server 404`));
    problems.push(...inlineHTMLProblems(serverSectionsHTML, `${theme} server /sections/`));
    for (const preview of previews) problems.push(...inlineHTMLProblems(preview.html, `${theme} server /preview/${preview.token}/`));
    problems.push(...inlineHTMLProblems(swapped, `${theme} server /preview/lp_sections/section/hero/`));
    problems.push(...inlineHTMLProblems(sample, `${theme} server /preview/lp_sections/sample/sectionHero/_default/`));
    problems.push(...inlineHTMLProblems(thumb, `${theme} server /preview/lp_sections/sample/_draft/hero/`));
    for (const file of walkFiles(staticOut, ".html")) {
      const label = `${theme} static ${relative(staticOut, file).split(sep).join("/")}`;
      problems.push(...inlineHTMLProblems(readFileSync(file, "utf8"), label));
    }
    expect(problems).toEqual([]);
    // Analytics is the only third-party script, so a host CSP allows one extra origin.
    const scriptOrigins = new Set(externalScriptOrigins(serverHTML));
    for (const file of walkFiles(staticOut, ".html")) {
      for (const origin of externalScriptOrigins(readFileSync(file, "utf8"))) scriptOrigins.add(origin);
    }
    expect([...scriptOrigins]).toEqual(["https://plausible.io"]);
    expect(serverHTML).toContain('<script defer data-domain="example.com" src="https://plausible.io/js/script.js"></script>');
    expect(readFileSync(join(staticOut, "index.html"), "utf8")).toContain(
      '<script defer data-domain="example.com" src="https://plausible.io/js/script.js"></script>',
    );
    expect(speculationRules).toBe('"/speculationrules.json"');
    // The front door logs server-rendered 404s itself; only the static export reports them.
    if (theme === "starter") expect(serverNotFoundHTML).toContain("Page not found");
    expect(serverNotFoundHTML).not.toContain("data-not-found-beacon");
    expect(readFileSync(join(staticOut, "404.html"), "utf8")).toContain(`<meta name="not-found-beacon" content="${beaconURL}" data-not-found-beacon>`);
    expect(walkFiles(staticOut, ".js").some((file) => readFileSync(file, "utf8").includes("sendBeacon"))).toBe(true);

    if (defaultSections) {
      for (const part of ["cms-section-hero", "cms-columns-3", "cms-section-cards", "cms-cta-accent", "<summary>Fixture question?</summary>", "cms-section-quote", "cms-section-logos", "<pre><code>docker compose up</code></pre>", "data-copy-command"]) {
        expect(sectionsPage).toContain(part);
      }
      for (const content of ["Column one", "Column two", "Column three", "Card one", "Card two", "Act now", "Fixture answer.", "Fixture quote", "Ada", "Engineer", "One step."]) {
        expect(sectionsPage).toContain(content);
      }
      expect(sectionsPage).toMatch(/<h3[^>]*>\s*<a\s(?=[^>]*href="\/one\/")[^>]*>Card one<\/a>\s*<\/h3>/);
      expect(sectionsPage).toMatch(/<a\s(?=[^>]*class="cms-button")(?=[^>]*href="\/go\/")[^>]*>Go<\/a>/);
      const hero = sectionFragment(sectionsPage, "cms-section-hero");
      expect(hero).toContain("cms-hero-media");
      expect(hero).toContain("<img");
      expect(hero).toContain('alt="Hero image"');
      const card = sectionFragment(sectionsPage, "cms-section-cards");
      expect(card).toContain('class="cms-card-image"');
      expect(card).toContain('alt="Card image"');
      const logos = sectionFragment(sectionsPage, "cms-section-logos");
      expect(logos).toContain("<img");
      expect(logos).toContain('alt="Logo"');
      expect(sectionsPage).not.toContain("Hidden fixture");
      expect(sectionsPage).not.toContain("Hidden comparison");
      expect(sectionsPage.match(/<table/g)?.length).toBe(1);
      expect(sectionsPage).toMatch(/<div class="cms-comparison-scroll" tabindex="0" role="region" aria-labelledby="([^"]+)"[^>]*>\s*<table class="cms-comparison"[^>]*>\s*<caption id="\1"[^>]*>Fixture comparison <span lang="en">table<\/span><\/caption>/);
      const tableStart = sectionsPage.indexOf('<table class="cms-comparison"');
      const tableEnd = sectionsPage.indexOf("</table>", tableStart);
      const table = sectionsPage.slice(tableStart, tableEnd < 0 ? undefined : tableEnd);
      for (const content of ["Sill", "Other", "Third", "Row one", "Row two", "Row three", "Row four", "A note", "Free"]) expect(table).toContain(content);
      expect(table.match(/<th scope="col"/g)?.length).toBe(3);
      expect(table.match(/<th scope="row"/g)?.length).toBe(4);
      expect(table.match(/cms-comparison-icon/g)?.length).toBe(11);
      expect(table).toMatch(/<span class="cms-comparison-icon" aria-hidden="true"[^>]*><\/span><span class="cms-visually-hidden"[^>]*>Yes<\/span>/);
      const faqGraphs = jsonLdGraphs(sectionsPage).flatMap((graph) => Array.isArray(graph["@graph"]) ? graph["@graph"] : []);
      const faqNodes = faqGraphs.filter((node): node is Record<string, unknown> => isRecord(node) && node["@type"] === "FAQPage");
      expect(faqNodes).toHaveLength(1);
      const faqNode = faqNodes[0];
      const questions = Array.isArray(faqNode?.mainEntity) ? faqNode.mainEntity : [];
      expect(questions[0]).toMatchObject({ "@type": "Question", name: "Fixture question?", acceptedAnswer: { "@type": "Answer", text: "Fixture answer." } });
    }
  }

  // Disconnecting analytics removes the one script a page loads from another
  // origin, so a host CSP needs no third-party script-src.
  settings.analytics = null;
  const disconnectedOut = join(work, "static-disconnected");
  await build("static", disconnectedOut, apiURL, getThemeKey(process.env.SITE_THEME || "starter"));
  const disconnectedHome = readFileSync(join(disconnectedOut, "index.html"), "utf8");
  expect(disconnectedHome).not.toContain("plausible");
  expect(disconnectedHome).not.toContain('<script defer data-domain');
  const disconnectedOrigins = new Set<string>();
  const disconnectedAnalytics: string[] = [];
  for (const file of walkFiles(disconnectedOut, ".html")) {
    const html = readFileSync(file, "utf8");
    for (const origin of externalScriptOrigins(html)) disconnectedOrigins.add(origin);
    const label = `static-disconnected ${relative(disconnectedOut, file).split(sep).join("/")}`;
    for (const tag of analyticsScriptTags(html)) disconnectedAnalytics.push(`${label}: ${tag}`);
  }
  expect([...disconnectedOrigins]).toEqual([]);
  expect(disconnectedAnalytics).toEqual([]);
}, 240_000);
