import { spawn, type ChildProcess } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, type Server, type ServerResponse } from "node:http";
import { join } from "node:path";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { themes } from "../src/themes/index";
import { freePort, waitForServer } from "./renderer-server";
import { builtinContentModel } from "../src/lib/cms";

// WCAG 2.2 AA on every template of every theme: axe in a real browser, in
// each color scheme and at 320 pixels, and the criteria axe has no rule for.
// Bun.WebView is the system WebKit on macOS and an installed Chrome elsewhere.

const webRoot = new URL("..", import.meta.url).pathname;
const apiPrefix = "/api/public/v1";
// A theme that loses dark mode fails here. Twenty Twenty-Five has none.
const colorSchemes: Record<string, string[]> = { starter: ["light", "dark"], business: ["light", "dark"], twentytwentyfive: ["light"] };

// The fixture is one page for each template, with text only in the page's own language.

const longWord = "Donaudampfschifffahrtselektrizitätenhauptbetriebswerkbauunterbeamtengesellschaft";
const block = (text: string, extra: Record<string, unknown> = {}) => ({ _type: "block", style: "normal", markDefs: [], children: [{ _type: "span", text }], ...extra });
const linked = { _type: "block", style: "normal", markDefs: [{ _key: "l", _type: "link", href: "/about/" }], children: [{ _type: "span", text: "Text with " }, { _type: "span", text: "a link in it", marks: ["l"] }, { _type: "span", text: " and " }, { _type: "span", text: "code", marks: ["code"] }] };
const image = { src: "/media/picture.svg", alt: "A lighthouse", width: 1200, height: 800 };
const buttons = [{ text: "Start", href: "/start/" }, { text: "More", href: "/more/" }];
const sections = (background: string) => [
  { _type: "sectionHero", label: "Label", heading: `${background} hero ${longWord}`, subheading: "Subheading", buttons, image },
  { _type: "sectionColumns", label: "Label", heading: `${background} columns`, columns: [{ blocks: [block(longWord, { style: "h3" }), linked] }, { blocks: [block("Good", { listItem: "bullet", itemKind: "check" }), block("Careful", { listItem: "number", itemKind: "caveat" })] }] },
  { _type: "sectionCards", label: "Label", heading: `${background} cards`, intro: "Intro", buttons, cards: [{ title: `${background} card`, text: "Text", badge: "New", href: "/card/", linkLabel: `Read ${background}`, image }, { title: `${background} linked ${longWord}`, text: "Text", href: "/linked/" }] },
  { _type: "sectionCta", label: "Label", heading: `${background} call`, text: "Text", button: buttons[0] },
  { _type: "sectionQuote", label: "Label", quote: "Quote", name: "Ada", role: "Engineer", photo: image },
  { _type: "sectionLogos", label: "Label", heading: `${background} logos`, logos: [{ ...image, alt: "Acme", href: "/acme/" }, { ...image, alt: "Globex" }] },
  { _type: "sectionFaq", label: "Label", heading: `${background} questions`, intro: "Intro", buttons, items: [{ question: "Why?", badge: "New", answer: [linked] }] },
  { _type: "sectionInstall", label: "Label", heading: `${background} install`, intro: "Intro", commands: [{ label: "macOS", command: `brew install ${longWord}` }] },
  { _type: "sectionComparison", label: "Label", heading: `${background} comparison`, intro: "Intro", columns: [{ heading: "Sill", highlighted: true }, { heading: "Other" }, { heading: "Third" }], rows: [{ label: "Fast", note: "Note", cells: [{ value: "text", text: "Yes, very" }, { value: "no" }, { value: "partial" }] }] },
];
const allSections = ["default", "muted", "accent", "dark"].flatMap((background) =>
  sections(background).map((section, index) => ({ ...section, _key: `${background}${index}`, settings: { background, ...(background === "dark" ? { width: "full" } : {}) } })),
);

const news = { id: "00000000-0000-4000-8000-0000000000a1", taxonomy: "category", slug: "news", name: "News" };
let entryCount = 0;
const entry = (type: string, lang: string, slug: string, title: string, body: unknown[], extra: Record<string, unknown> = {}) => {
  const id = String(++entryCount).padStart(12, "0");
  return { id: `00000000-0000-4000-8000-${id}`, type, lang, slug, title, body, translation_group: `00000000-0000-4000-9000-${id}`, seo: {}, published_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z", translations: [], terms: [], ...extra };
};
const post = entry("post", "en", "post", `Post ${longWord}`, [linked, block(longWord), block("Second level", { style: "h2" }), block("Third level", { style: "h3" }), block("Quoted", { style: "blockquote" }), block("One", { listItem: "bullet" }), { _type: "image", ...image, caption: "A caption" }], {
  terms: [news, { ...news, id: "00000000-0000-4000-8000-0000000000a2", taxonomy: "tag", slug: "sea", name: "Sea" }],
  cover: { id: "00000000-0000-4000-8000-0000000000c1", mime: "image/svg+xml", url: image.src, alt: image.alt, width: 1200, height: 800 },
});
const entries = [
  entry("page", "en", "home", "Home page", [linked], { seo: { og_image: image.src } }),
  entry("page", "en", "sections", "Every section", allSections),
  entry("page", "en", "cards", "Cards without a heading", [{ _type: "sectionCards", _key: "c", cards: [{ title: "First card" }, { title: "Second card" }] }]),
  post,
  entry("post", "en", "shared", "Post with a share image", [block("Only the shared-image post body")], { seo: { og_image: image.src } }),
  ...Array.from({ length: 10 }, (_, index) => entry("post", "en", `more-${index}`, `Post number ${index}`, [block("Text")])),
  entry("page", "he", "home", "דף הבית", [block("טקסט בעברית"), ...allSections.slice(0, 1).map((section) => ({ ...section, label: "תווית", heading: "כותרת", subheading: "טקסט", buttons: [{ text: "התחלה", href: "/he/" }] })),
    { _type: "sectionQuote", _key: "q", quote: "ציטוט", name: "עדה" },
    { _type: "sectionColumns", _key: "l", columns: [{ blocks: [block("זהירות", { listItem: "bullet", itemKind: "caveat" })] }] },
    { _type: "sectionInstall", _key: "i", commands: [{ command: "123" }] },
    { _type: "sectionComparison", _key: "t", heading: "השוואה", columns: [{ heading: "א" }, { heading: "ב" }], rows: [{ label: "שורה", cells: [{ value: "yes" }, { value: "partial" }] }] }]),
  ...Array.from({ length: 11 }, (_, index) => entry("post", "he", `post-${index}`, `פוסט ${index}`, [block("טקסט")], { terms: [{ ...news, name: "חדשות" }] })),
];
const menuItem = (label: string, href: string, children: Record<string, unknown>[] = []) => ({ label, ...(href ? { href } : {}), new_tab: false, children });
const menus: Record<string, Record<string, unknown>[]> = {
  "main/en": [menuItem("About", "/about/"), menuItem("Products", "", [menuItem("Sections", "/sections/"), menuItem("Cards", "/cards/", [menuItem("Deeper", "/deeper/")])]), menuItem("Journal", "/blog/", [menuItem("Latest", "/latest/")])],
  "footer/en": [menuItem("Company", "", [menuItem("Contact", "/contact/")]), menuItem("Privacy", "/privacy/")],
};
const globals: Record<string, Record<string, unknown>> = {
  en: { address: "1 Example Street", phone: "+44 20 7946 0000", email: "hello@example.com", social_links: [{ label: "Mastodon", href: "https://example.com/a" }, { label: "GitHub", href: "https://example.com/b" }], footer_text: "Footer text" },
  he: { social_links: [{ label: "רשת", href: "https://example.com/a" }] },
};

function answer(path: string, query: URLSearchParams): unknown {
  const [resource = "", first = "", second = "", third = ""] = path.split("/").slice(1).map(decodeURIComponent);
  const posts = (lang: string) => entries.filter((item) => item.type === "post" && item.lang === lang);
  if (path === "/languages") return { data: [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" }, { code: "he", url_prefix: "he", is_default: false, direction: "rtl" }] };
  if (path === "/settings") return { data: { languages: { en: { site_name: "Fixture", home: { type: "page", slug: "home" } }, he: { site_name: "אתר", home: { type: "page", slug: "home" } } } } };
  if (path === "/redirects") return { data: [] };
  if (path === "/content-model") return { data: builtinContentModel };
  if (path === "/entries") {
    const limit = Number(query.get("limit") ?? 50);
    const offset = Number(query.get("cursor") ?? (Number(query.get("page") ?? 1) - 1) * limit);
    const all = entries.filter((item) => item.type === query.get("type") && item.lang === query.get("lang"));
    return { data: all.slice(offset, offset + limit), next_cursor: offset + limit < all.length ? String(offset + limit) : null, counts: { en: posts("en").length, he: posts("he").length } };
  }
  if (resource === "entries") return { data: entries.find((item) => item.type === first && item.lang === second && item.slug === third) };
  if (resource === "terms" && third) {
    const listed = third === "empty" ? [] : posts(second);
    const term = { ...news, slug: third, lang: second, name: second === "he" ? "חדשות" : "News", description: second === "he" ? "תיאור" : "A description", translation_group: "00000000-0000-4000-8000-0000000000b1", count: listed.length };
    return { term, data: listed.slice(0, Number(query.get("limit") ?? 10)), translations: [], next_cursor: null };
  }
  if (path === "/terms") return { data: [], next_cursor: null };
  if (resource === "menus") return { data: { location: first, lang: second, name: first, items: menus[`${first}/${second}`] ?? [] } };
  if (resource === "globals") return { data: globals[first] ?? {} };
  if (path === "/search") return { data: ["nothing", "אין"].includes(query.get("q") ?? "") ? [] : posts(query.get("lang") ?? "").slice(0, 3).map((item) => ({ type: item.type, slug: item.slug, title: item.title, excerpt: item.title, rank: 1, url: "", published_at: item.published_at })) };
  return undefined;
}

function mockCMS(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://cms.test");
    const send = (response: ServerResponse, status: number, type: string, body: string | Uint8Array) => response.writeHead(status, { "content-type": type, "access-control-allow-origin": "*" }).end(req.method === "HEAD" ? undefined : body);
    if (url.pathname.startsWith("/media/")) return send(res, 200, "image/svg+xml", '<svg xmlns="http://www.w3.org/2000/svg" width="1200" height="800"/>');
    if (url.pathname === "/axe.js") return void Bun.file(new URL("../node_modules/axe-core/axe.min.js", import.meta.url)).text().then((source) => send(res, 200, "text/javascript", source));
    const path = url.pathname.slice(apiPrefix.length);
    if (path === "/preview") return send(res, 410, "application/json", '{"error":"gone"}');
    if (path === "/search" && url.searchParams.get("q") === "refused") return send(res, 422, "application/json", '{"error":"too long"}');
    const body = answer(path, url.searchParams);
    const found = body !== undefined && JSON.stringify(body) !== "{}";
    return send(res, found ? 200 : 404, "application/json", JSON.stringify(found ? body : { error: "not found" }));
  });
}

// Each template's path, the status it answers and text only that template shows
// in <main>, so that the "not found" page cannot pass in another's place.
const notFound = /Page not found|We can’t find that page|Nothing lives at this address/;
const noResults = /No results for|Nothing on the site matches/;
const pages: Record<string, [path: string, status: number, shows: RegExp]> = {
  "home": ["/", 200, /Text with a link in it/],
  "page with every section": ["/sections/", 200, /default comparison/],
  "cards without a heading": ["/cards/", 200, /Second card/],
  "post": ["/blog/post/", 200, /Second level/],
  "post with a share image": ["/blog/shared/", 200, /Only the shared-image post body/],
  "blog list": ["/blog/", 200, /Post number 0/],
  "second blog page": ["/blog/page/2/", 200, /Post number 9/],
  "term archive": ["/category/news/", 200, /A description/],
  "empty term archive": ["/category/empty/", 200, /Nothing has been published here yet/],
  "search": ["/search/", 200, /Enter search terms|Type a word or two/],
  "search results": ["/search/?q=post", 200, /(Search|Matches for)[\s\S]*Post with a share image/],
  "search without results": ["/search/?q=nothing", 200, noResults],
  "refused search": ["/search/?q=refused", 422, /limited to 12 words/],
  "not found": ["/no-such-page/", 404, notFound],
  "expired preview": ["/preview/pv_expired/", 410, /This preview link has expired/],
  "right-to-left home": ["/he/", 200, /טקסט בעברית/],
  "right-to-left list": ["/he/blog/", 200, /פוסט 0/],
  "right-to-left term archive": ["/he/category/news/", 200, /תיאור/],
  "right-to-left search results": ["/he/search/?q=פוסט", 200, /(Search|Matches for)[\s\S]*פוסט 1/],
  "right-to-left search without results": ["/he/search/?q=אין", 200, noResults],
};

let api: Server;
let apiURL = "";
let work = "";
const renderers = new Map<string, { origin: string; child: ChildProcess }>();

async function start(theme: string): Promise<void> {
  const port = await freePort();
  const child = spawn("node", [join(work, "out", "server", "entry.mjs")], {
    cwd: webRoot,
    env: { ...process.env, HOST: "127.0.0.1", PORT: String(port), CMS_API_URL: apiURL, SITE_URL: "https://accessibility.test/", SITE_THEME: theme },
    stdio: "ignore",
  });
  renderers.set(theme, { origin: `http://127.0.0.1:${port}`, child });
  await waitForServer(`http://127.0.0.1:${port}/`, child);
}

beforeAll(async () => {
  work = mkdtempSync(join(webRoot, ".accessibility-"));
  api = mockCMS();
  await new Promise<void>((resolve) => api.listen(0, "127.0.0.1", resolve));
  const address = api.address();
  if (!address || typeof address === "string") throw new Error("mock CMS did not bind");
  apiURL = `http://127.0.0.1:${address.port}`;
  const build = Bun.spawn(["bun", "run", "build"], {
    cwd: webRoot,
    env: { ...process.env, OUTPUT: "server", ASTRO_OUT_DIR: join(work, "out"), ASTRO_CACHE_DIR: join(work, "cache"), ASTRO_TELEMETRY_DISABLED: "1", CMS_API_URL: apiURL, CMS_MEDIA_URL: apiURL, SITE_URL: "https://accessibility.test/" },
    stdout: "pipe",
    stderr: "pipe",
  });
  const [stdout, stderr] = await Promise.all([new Response(build.stdout).text(), new Response(build.stderr).text()]);
  if ((await build.exited) !== 0) throw new Error(`build failed\n${stdout}\n${stderr}`);
  await Promise.all(Object.keys(themes).map(start));
}, 240_000);

afterAll(async () => {
  for (const { child } of renderers.values()) child.kill();
  Bun.WebView.closeAll();
  await new Promise<void>((resolve) => api.close(() => resolve()));
  rmSync(work, { recursive: true, force: true });
});

// The checks below run in the page, so each is self-contained.

declare const axe: typeof import("axe-core");

async function axeProblems(): Promise<string[]> {
  const { violations } = await axe.run(document, { resultTypes: ["violations"], runOnly: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"] });
  return violations.flatMap((violation) => violation.nodes.map((node) => `${violation.id}: ${node.target.join(" ")}: ${[...node.any, ...node.all, ...node.none][0]?.message ?? violation.help}`));
}

function structureProblems(): string[] {
  const problems: string[] = [];
  const drawn = (element: Element) => element.getClientRects().length > 0;
  const headings = [...document.querySelectorAll("h1")].filter(drawn).length;
  if (headings !== 1) problems.push(`${headings} h1 elements`);
  const mains = document.querySelectorAll("main").length;
  if (mains !== 1) problems.push(`${mains} main elements`);
  for (const element of document.querySelectorAll('[tabindex="0"]:not([role])')) if (drawn(element)) problems.push(`a tab stop without a role: ${element.textContent?.trim()}`);
  for (const img of document.querySelectorAll("a img")) {
    const alt = img.getAttribute("alt")?.trim();
    if (alt && img.closest("a")?.textContent?.includes(alt)) problems.push(`alt text repeats its link's text: ${alt}`);
  }
  if (document.querySelector('[role="alert"]')) {
    const field = document.querySelector("main input");
    const message = document.getElementById(field?.getAttribute("aria-describedby") ?? "");
    if (field?.getAttribute("aria-invalid") !== "true" || !message?.matches('[role="alert"]')) problems.push("the refused field does not name its error message");
  }
  return problems;
}

// WCAG 3.1.2: on a page in another script, every Latin word is the theme's own
// English and must say so. The language switcher shows codes, not words.
function languageProblems(): string[] {
  const words = /[A-Za-z]{2}/;
  const english = (element: Element | null) => element?.closest("[lang]")?.getAttribute("lang") === "en";
  const problems: string[] = [];
  const walker = document.createTreeWalker(document.documentElement, NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) {
    const text = walker.currentNode.textContent?.trim() ?? "";
    const parent = walker.currentNode.parentElement;
    if (words.test(text) && !parent?.matches("script, title:not([lang]), a[hreflang]") && !english(parent)) problems.push(`English text without lang: ${text}`);
  }
  for (const element of document.querySelectorAll("[aria-label]")) {
    const label = element.getAttribute("aria-label") ?? "";
    if (words.test(label) && !english(element)) problems.push(`English aria-label without lang: ${label}`);
  }
  for (const element of document.querySelectorAll('body [lang="en"]')) {
    const own = [...element.childNodes].filter((node) => node.nodeType === Node.TEXT_NODE).map((node) => node.textContent).join("");
    if (/[\u0590-\u05ff]/.test(own)) problems.push(`page language marked as English: ${own.trim()}`);
  }
  return problems;
}

function reflowProblems(): string[] {
  const extra = document.documentElement.scrollWidth - document.documentElement.clientWidth;
  if (extra <= 0) return [];
  const widest = [...document.querySelectorAll("body *")].find((element) => element.getBoundingClientRect().right > document.documentElement.clientWidth + 1);
  return [`the page scrolls sideways by ${extra}px: ${widest?.tagName.toLowerCase()}.${widest?.className}`];
}

// WCAG 1.4.11 and 2.4.7, which axe leaves to a person: the edge of a field and
// the ring of a focused control stand out 3:1, and (2.4.11) nothing covers what
// is focused. Backwards, because then the page scrolls up under a sticky header.
function controlProblems(): string[] {
  const problems: string[] = [];
  const context = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  if (!context) return ["no canvas"];
  const channels = (color: string) => {
    context.clearRect(0, 0, 1, 1);
    context.fillStyle = color;
    context.fillRect(0, 0, 1, 1);
    return [...context.getImageData(0, 0, 1, 1).data];
  };
  const luminance = (color: string) => {
    const [r = 0, g = 0, b = 0] = channels(color).map((value) => (value / 255 <= 0.04045 ? value / 255 / 12.92 : ((value / 255 + 0.055) / 1.055) ** 2.4));
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const contrast = (first: string, second: string) => (Math.max(luminance(first), luminance(second)) + 0.05) / (Math.min(luminance(first), luminance(second)) + 0.05);
  const behind = (element: Element | null): string => {
    if (!element) return "white";
    const color = getComputedStyle(element).backgroundColor;
    return (channels(color)[3] ?? 0) > 250 ? color : behind(element.parentElement);
  };
  const name = (element: Element) => `${element.tagName.toLowerCase()} "${(element.getAttribute("aria-label") ?? element.getAttribute("name") ?? element.textContent ?? "").trim().slice(0, 40)}"`;
  for (const field of document.querySelectorAll("input")) {
    const style = getComputedStyle(field);
    const ratio = contrast(style.borderTopColor, behind(field.parentElement));
    if (parseFloat(style.borderTopWidth) === 0 || ratio < 3) problems.push(`${name(field)}: border contrast ${ratio.toFixed(2)}, want 3`);
  }
  const stops = [...document.querySelectorAll<HTMLElement>("a[href], button, input, summary, [tabindex='0']")].filter((element) => element.tabIndex >= 0 && element.checkVisibility({ visibilityProperty: true }));
  window.scrollTo(0, document.documentElement.scrollHeight);
  for (const stop of stops.reverse()) {
    stop.focus();
    if (document.activeElement !== stop) continue;
    // WebKit scrolls to a focused element later, and only the scroll shows what covers it.
    stop.scrollIntoView({ block: "nearest" });
    const style = getComputedStyle(stop);
    const ratio = contrast(style.outlineColor, behind(stop.parentElement));
    if (style.outlineStyle === "none" || ratio < 3) problems.push(`${name(stop)}: focus ring ${style.outlineStyle}, contrast ${ratio.toFixed(2)}, want 3`);
    const box = stop.getBoundingClientRect();
    const seen = [0.1, 0.5, 0.9].some((x) => [0.1, 0.5, 0.9].some((y) => {
      const top = document.elementFromPoint(box.left + box.width * x, box.top + box.height * y);
      return top !== null && (stop.contains(top) || top.contains(stop));
    }));
    if (!seen) problems.push(`${name(stop)}: covered while focused`);
    stop.blur();
  }
  return problems;
}

const run = (view: Bun.WebView, check: () => string[] | Promise<string[]>) => view.evaluate<string[]>(`(${check.toString()})()`);
const setScheme = (view: Bun.WebView, scheme: string) => view.evaluate(`document.querySelector('meta[name="color-scheme"]').content = ${JSON.stringify(scheme)}`);

// A key press or a click may still be on its way through the page when press() returns.
async function until(view: Bun.WebView, script: string): Promise<boolean> {
  for (let attempt = 0; attempt < 40; attempt++) {
    if (await view.evaluate<boolean>(script)) return true;
    await Bun.sleep(25);
  }
  return false;
}

async function open(theme: string, path: string, width: number, height = 900): Promise<Bun.WebView> {
  const view = new Bun.WebView({ width, height, backend: process.platform === "darwin" ? "webkit" : { type: "chrome", url: false } });
  await visit(view, theme, path);
  // WebKit draws no focus ring and sends no focus events until the page has the window's focus.
  await view.evaluate(`document.querySelector("a").focus()`);
  if (!(await until(view, "document.hasFocus()"))) throw new Error("the page did not get focus");
  await view.evaluate("document.activeElement.blur()");
  return view;
}

async function visit(view: Bun.WebView, theme: string, path: string, expected = 200): Promise<void> {
  const url = `${renderers.get(theme)?.origin}${path}`;
  const status = (await fetch(url)).status;
  if (status !== expected) throw new Error(`${theme} answered ${status} for ${path}`);
  await view.navigate(url);
  // navigate can return before the page's scripts have run.
  await view.evaluate(`new Promise((done) => document.readyState === "complete" ? done(true) : addEventListener("load", () => done(true), { once: true }))`);
}

test("every theme lists its color schemes", () => {
  expect(Object.keys(colorSchemes).sort()).toEqual(Object.keys(themes).sort());
});

for (const theme of Object.keys(themes)) {
  test(`${theme}: every template passes axe and the checks axe has no rule for`, async () => {
    const problems: Record<string, string[]> = {};
    const note = (where: string, found: string[]) => {
      if (found.length > 0) problems[where] = [...new Set(found)];
    };
    await using view = await open(theme, "/", 1280);
    for (const [name, [path, status, shows]] of Object.entries(pages)) {
      await view.resize(1280, 900);
      await visit(view, theme, path, status);
      expect(await view.evaluate<string>(`document.querySelector("main").textContent`)).toMatch(shows);
      await view.evaluate(`new Promise((done, fail) => { const script = document.createElement("script"); script.src = ${JSON.stringify(`${apiURL}/axe.js`)}; script.onload = () => done(true); script.onerror = () => fail(new Error("axe did not load")); document.head.append(script); })`);
      note(name, await run(view, structureProblems));
      if (path.startsWith("/he/")) note(`${name}, language`, await run(view, languageProblems));
      for (const [width, height] of [[1280, 900], [320, 640]] as const) {
        await view.resize(width, height);
        for (const scheme of colorSchemes[theme] ?? []) {
          await setScheme(view, scheme);
          const found = [...(await run(view, axeProblems)), ...(await run(view, controlProblems))];
          note(`${name}, ${scheme}, ${width}px`, width === 320 ? [...found, ...(await run(view, reflowProblems))] : found);
        }
      }
    }
    expect(problems).toEqual({});
  }, 240_000);
}

// Bun.WebView cannot turn forced colors on, so this reads the rule in the built stylesheet.
test("forced colors remove the theme's fill from a full-width section", async () => {
  const origin = renderers.get("starter")?.origin;
  const html = await (await fetch(`${origin}/sections/`)).text();
  const sheets = await Promise.all([...html.matchAll(/href="(\/_astro\/[^"]+\.css)"/g)].map(async ([, path]) => (await fetch(`${origin}${path}`)).text()));
  expect(sheets.join("\n")).toMatch(/@media \(forced-colors: ?active\) ?\{\.cms-section\{border-image-source:none ?!important/);
});

for (const theme of Object.keys(themes)) {
  test(`${theme}: a submenu opens on focus and Escape closes it, one level at a time`, async () => {
    await using view = await open(theme, "/", 1280);
    const item = (label: string) => `[...document.querySelectorAll("header nav .menu-heading, header nav a")].find((item) => item.textContent.trim() === "${label}" && item.getClientRects().length > 0)`;
    const focus = (label: string) => view.evaluate(`${item(label)}.focus()`);
    const shows = (focused: string, open: string[], closed: string[]) =>
      until(view, `document.activeElement.textContent.trim() === "${focused}" && ${open.map((label) => `!!${item(label)}`).concat(closed.map((label) => `!${item(label)}`)).join(" && ")}`);
    const expanded = (value: boolean) => until(view, `document.activeElement.matches('button[aria-expanded="${value}"]')`);
    await focus("Products");
    expect(await shows("Products", ["Sections"], ["Deeper"])).toBe(true);
    await focus("Cards");
    await focus("Deeper");
    await view.press("Escape");
    expect(await shows("Cards", ["Sections"], ["Deeper"])).toBe(true);
    await view.press("Escape");
    expect(await shows("Products", [], ["Sections", "Deeper"])).toBe(true);
    expect(await expanded(false)).toBe(true);
    await view.press("Space");
    expect(await shows("Products", ["Sections"], ["Deeper"])).toBe(true);
    expect(await expanded(true)).toBe(true);
  }, 30_000);
}

for (const theme of Object.keys(themes)) {
  const heading = (label: string) => `[...document.querySelectorAll("header nav .menu-heading, header nav a")].find((item) => item.textContent.trim() === "${label}" && item.getClientRects().length > 0)`;

  test(`${theme}: Escape closes the submenu with focus, not one the pointer holds open`, async () => {
    await using view = await open(theme, "/", 1280);
    // The click leaves the pointer over Journal without following its link.
    await view.evaluate(`addEventListener("click", (event) => event.preventDefault(), true)`);
    await view.click('header [data-submenus] a[href="/blog/"]');
    for (const label of ["Products", "Cards", "Deeper"]) await view.evaluate(`${heading(label)}.focus()`);
    expect(await until(view, `!!(${heading("Latest")}) && document.activeElement.textContent.trim() === "Deeper"`)).toBe(true);
    await view.press("Escape");
    expect(await until(view, `document.activeElement.textContent.trim() === "Cards" && !(${heading("Deeper")}) && !!(${heading("Latest")})`)).toBe(true);
  }, 30_000);

  test(`${theme}: a click reopens a submenu that Escape closed under the pointer`, async () => {
    await using view = await open(theme, "/", 1280);
    const button = "header [data-submenus] button.menu-heading";
    await view.click(button);
    expect(await until(view, `!!(${heading("Sections")})`)).toBe(true);
    await view.press("Escape");
    expect(await until(view, `!(${heading("Sections")})`)).toBe(true);
    await view.click(button);
    expect(await until(view, `!!(${heading("Sections")}) && document.querySelector(${JSON.stringify(button)}).getAttribute("aria-expanded") === "true"`)).toBe(true);
  }, 30_000);
}

test("business: a click on blank page closes the phone menu", async () => {
  await using view = await open("business", "/", 390);
  await view.click(".business-nav-disclosure > summary");
  expect(await until(view, `document.querySelector(".business-nav-disclosure").open`)).toBe(true);
  // A click inside the open panel, off its links, leaves it open.
  await view.evaluate(`document.querySelector(".business-nav-mobile a").focus()`);
  await view.click(".business-nav-mobile .menu-heading");
  expect(await view.evaluate<boolean>(`document.querySelector(".business-nav-disclosure").open`)).toBe(true);
  await view.evaluate(`document.querySelector(".business-nav-mobile a").focus()`);
  await view.click(".business-footer-brand p");
  expect(await until(view, `!document.querySelector(".business-nav-disclosure").open`)).toBe(true);
}, 30_000);

test("business: the phone menu closes on Escape and when focus leaves it", async () => {
  await using view = await open("business", "/", 390);
  const enter = async () => {
    await view.click(".business-nav-disclosure > summary");
    expect(await until(view, `document.querySelector(".business-nav-disclosure").open`)).toBe(true);
    await view.evaluate(`document.querySelector(".business-nav-mobile a").focus()`);
  };
  await enter();
  await view.press("Escape");
  expect(await until(view, `!document.querySelector(".business-nav-disclosure").open && document.activeElement.matches("summary")`)).toBe(true);
  await enter();
  await view.evaluate(`document.querySelector("main a").focus()`);
  expect(await until(view, `!document.querySelector(".business-nav-disclosure").open`)).toBe(true);
}, 30_000);

test("twentytwentyfive: the phone menu is a modal dialog that gives focus back", async () => {
  await using view = await open("twentytwentyfive", "/", 390);
  // WebKit gives a clicked button no focus, so there is none to give back.
  await view.evaluate(`document.querySelector(".tt5-menu-open").focus()`);
  await view.press("Space");
  expect(await until(view, `document.querySelector("#tt5-menu").matches(":modal")`)).toBe(true);
  // Modal: the page behind takes no focus.
  await view.evaluate(`document.querySelector("main a").focus()`);
  expect(await until(view, `document.querySelector("#tt5-menu").contains(document.activeElement)`)).toBe(true);
  await view.press("Escape");
  expect(await until(view, `!document.querySelector("#tt5-menu").open && document.activeElement.matches(".tt5-menu-open")`)).toBe(true);
}, 30_000);

test("twentytwentyfive: without script, the open phone menu keeps focus off the page it covers", async () => {
  await using view = await open("twentytwentyfive", "/", 390);
  // The script hides the <details>, so showing it again is the page without script.
  await view.evaluate(`(() => { const menu = document.querySelector(".tt5-nav-overlay"); menu.hidden = false; menu.open = true; menu.querySelector("a").focus(); document.querySelector("main a").focus(); })()`);
  expect(await view.evaluate<string>(`document.activeElement.closest("main, .tt5-nav-overlay")?.className ?? "nothing"`)).toBe("tt5-nav-overlay");
}, 30_000);
